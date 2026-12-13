//go:build integration

package api_test

import (
	"net/http"
	"testing"
	"time"

	"yreader/backend/internal/api"
)

func TestOPT04SwitchLatestChapter(t *testing.T) {
	for _, tc := range []struct {
		name, oldDate, targetDate string
		switchSource              bool
	}{
		{"target_has_date", "2026-01-01T00:00:00Z", "2026-02-07T03:00:00Z", true},
		{"target_date_unknown", "2026-01-01T00:00:00Z", "", true},
		{"dry_run_only", "2026-01-01T00:00:00Z", "2026-02-07T03:00:00Z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newWave24Server(t, newTOCMock(nil), nil)
			book, _, _ := wave24SeedSwitch(t, s)
			path := wave24BookPath(book.BookID)
			db := s.db
			execWave14(t, db, "UPDATE books SET total_chapters=3, latest_chapter_title='Old Source Finale', latest_chapter_at=$2::timestamptz WHERE id=$1", book.BookID, tc.oldDate)
			execWave14(t, db, "UPDATE chapters SET title='New Source Finale', published_at=NULLIF($3,'')::timestamptz WHERE book_id=$1 AND source_id=$2 AND chapter_index=2", book.BookID, book.OtherSource, tc.targetDate)
			execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume) VALUES ($1,$2,NULL,3,'Trailing Volume','volume','', 'opt04-trailing-volume',true)", book.BookID, book.OtherSource)
			expect := func(sourceIsNew bool) {
				t.Helper()
				res := s.request(t.Context(), http.MethodGet, path, nil)
				if res.err != nil || res.status != http.StatusOK {
					t.Fatalf("detail HTTP=%d err=%v body=%s", res.status, res.err, res.body)
				}
				got := decodeWave14[api.Book](t, res.body)
				wantSource, title, date := book.ActiveSource, "Old Source Finale", tc.oldDate
				if sourceIsNew {
					wantSource, title, date = book.OtherSource, "New Source Finale", tc.targetDate
				}
				if got.ActiveSourceId == nil || *got.ActiveSourceId != wantSource || got.TotalChapters != 3 || got.LatestChapterTitle == nil || *got.LatestChapterTitle != title {
					t.Fatalf("SWITCH_LATEST_CHAPTER: want active=%s latest=%q with 3 readable chapters, got %s", wantSource, title, res.body)
				}
				dateMatches := date == "" && got.LatestChapterAt == nil ||
					date != "" && got.LatestChapterAt != nil && got.LatestChapterAt.UTC().Format(time.RFC3339) == date
				if !dateMatches {
					t.Fatalf("SWITCH_LATEST_CHAPTER: want last chapter date %q: %s", date, res.body)
				}
			}
			preview := s.request(t.Context(), http.MethodPost, path+"/switch-source", mustJSON(t, map[string]any{"source_id": book.OtherSource, "dry_run": true}))
			if preview.err != nil || preview.status != http.StatusOK {
				t.Fatalf("preview HTTP=%d err=%v body=%s", preview.status, preview.err, preview.body)
			}
			expect(false)
			if tc.switchSource {
				res := s.request(t.Context(), http.MethodPost, path+"/switch-source", wave24SwitchBody(t, book.OtherSource, ""))
				if res.err != nil || res.status != http.StatusOK {
					t.Fatalf("switch HTTP=%d err=%v body=%s", res.status, res.err, res.body)
				}
				expect(true)
			}
		})
	}
}
