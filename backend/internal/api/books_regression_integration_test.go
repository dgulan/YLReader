//go:build integration

package api_test

import (
	"net/http"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestSwitchRatioWithBookmarkOnCurrentChapter(t *testing.T) {
	s := newWave24Server(t, newTOCMock(nil), nil)
	book, _, _ := wave24SeedSwitch(t, s)
	// Both progress and bookmark miss the two title queries and resolve to index 0.
	execWave14(t, s.db, "UPDATE chapters SET title='风起', normalized_title='风起' WHERE book_id=$1 AND source_id=$2 AND chapter_index=0", book.BookID, book.ActiveSource)
	execWave14(t, s.db, "UPDATE reading_progress SET chapter_title='风起', normalized_title='风起' WHERE book_id=$1", book.BookID)
	execWave14(t, s.db, "INSERT INTO bookmarks(user_id,book_id,chapter_index,char_offset,chapter_title) VALUES($1,$2,0,17,'风起')", s.user, book.BookID)
	for _, preview := range []bool{true, false} {
		r := s.request(t.Context(), http.MethodPost, wave24BookPath(book.BookID)+"/switch-source",
			mustJSON(t, map[string]any{"source_id": book.OtherSource, "dry_run": preview}))
		if r.err != nil || r.status != http.StatusOK {
			t.Errorf("preview=%t HTTP=%d err=%v body=%s", preview, r.status, r.err, r.body)
			continue
		}
		got := decodeWave14[api.SwitchSourceResult](t, r.body)
		if got.DryRun != preview || got.Strategy != "ratio" || got.Confidence != 0.3 || got.ChapterIndex != 0 {
			t.Fatalf("preview=%t unexpected relocation %s", preview, r.body)
		}
		want := "第1章"
		if preview {
			want = "风起"
		}
		title := dbString(t, s.db, "SELECT chapter_title FROM bookmarks WHERE book_id=$1 AND chapter_index=0 AND char_offset=17", book.BookID)
		if title != want {
			t.Fatalf("preview=%t bookmark title=%q want %q", preview, title, want)
		}
	}
}

func TestSwitchBookmarkAfterDeletingActiveSource(t *testing.T) {
	s := newWave24Server(t, newTOCMock(nil), nil)
	book := seedMultiSourceBook(t, s.db, s.base, s.token, s.user, "删源后换源", 100, 50)
	execWave14(t, s.db, "UPDATE books SET total_chapters=100 WHERE id=$1", book.BookID)
	path := wave24BookPath(book.BookID)
	created := s.request(t.Context(), http.MethodPost, path+"/bookmarks",
		mustJSON(t, map[string]any{"chapter_index": 30, "chapter_title": "第31章", "char_offset": 17, "note": "保留"}))
	wave24AssertHTTP(t, created, http.StatusCreated, "")
	mark := decodeWave14[api.Bookmark](t, created.body)
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, "/sources/"+book.ActiveSource.String(), nil), http.StatusNoContent, "")
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodPost, path+"/switch-source", wave24SwitchBody(t, book.OtherSource, "")), http.StatusOK, "")
	list := s.request(t.Context(), http.MethodGet, path+"/bookmarks", nil)
	wave24AssertHTTP(t, list, http.StatusOK, "")
	got := decodeWave14[[]api.Bookmark](t, list.body)
	// Ratio fallback would land at index 15 and overwrite the title with 第16章.
	if len(got) != 1 || got[0].Id != mark.Id || got[0].ChapterIndex != 30 || got[0].ChapterTitle == nil ||
		*got[0].ChapterTitle != "第31章" || got[0].CharOffset != 17 || got[0].Note == nil || *got[0].Note != "保留" {
		t.Fatalf("lost or misplaced bookmark after source deletion: %s", list.body)
	}
}

func TestBookshelfLatestChapterAtSurvivesProgressUpdate(t *testing.T) {
	s := newWave24Server(t, newTOCMock(nil), nil)
	book, _, _ := wave24SeedSwitch(t, s)
	published := time.Date(2025, 3, 2, 1, 2, 3, 0, time.UTC)
	execWave14(t, s.db, "UPDATE books SET latest_chapter_at=$2, total_chapters=3 WHERE id=$1", book.BookID, published)
	readShelf := func() api.Book {
		t.Helper()
		r := s.request(t.Context(), http.MethodGet, "/books", nil)
		wave24AssertHTTP(t, r, http.StatusOK, "")
		page := decodeWave14[api.BookPage](t, r.body)
		if len(page.Items) != 1 || page.Items[0].Id != book.BookID || page.Items[0].LatestChapterAt == nil ||
			!page.Items[0].LatestChapterAt.Equal(published) {
			t.Fatalf("expected publication time %v in shelf: %s", published, r.body)
		}
		return page.Items[0]
	}
	before := readShelf()
	status, body := doJSONH(t, http.MethodPut, s.base+wave24BookPath(book.BookID)+"/progress", s.token,
		mustJSON(t, map[string]any{"chapter_index": 1, "char_offset": 15, "chapter_ratio": 0.2}),
		map[string]string{"If-Match": `"4"`})
	if status != http.StatusOK {
		t.Fatalf("progress update HTTP=%d body=%s", status, body)
	}
	after := readShelf()
	if after.Progress == nil || after.Progress.Version != 5 || after.Progress.ChapterIndex != 1 ||
		after.LastReadAt == nil || !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("progress did not refresh shelf metadata: %+v", after)
	}
}
