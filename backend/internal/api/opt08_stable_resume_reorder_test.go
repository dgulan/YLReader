//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/textnorm"
)

func TestOPT08UnchangedResumeDoesNotConflictWithOtherChapterReorder(t *testing.T) {
	const origin = "https://opt08-resume-preserve.fixture.invalid"
	const catalog = origin + "/catalog"
	page := func(order []string) string {
		titles := map[string]string{"a": "第一章 暮雨", "b": "第二章 清晨", "c": "第三章 山行"}
		out := "<ul class='list'>"
		for _, k := range order {
			out += fmt.Sprintf("<li><a href='/c/%s'>%s</a></li>", k, titles[k])
		}
		return out + "</ul>"
	}
	for _, tc := range []struct {
		name                                  string
		order                                 []string
		save                                  bool
		newIndex, versionDelta, bookmarkIndex int
		stale                                 bool
	}{
		{"other_positions_reorder", []string{"a", "c", "b"}, true, 0, 0, 2, false},
		{"genuine_relocation", []string{"b", "a", "c"}, true, 1, 1, 0, true},
		{"true_noop", []string{"a", "b", "c"}, true, 0, 0, 1, false},
		{"unknown_original_position", []string{"a", "c", "b"}, false, 0, 1, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{catalog: page([]string{"a", "b", "c"}), origin + "/c/a": "<p id='content'>仍为暮雨正文。</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, catalog, "续读对照")
			bookURL := base + "/books/" + book.String()
			progressURL := bookURL + "/progress"
			read := func() api.Progress {
				t.Helper()
				code, body := doJSON(t, http.MethodGet, progressURL, token, nil)
				var got api.Progress
				if err := json.Unmarshal(body, &got); code != http.StatusOK || err != nil {
					t.Fatalf("progress read %d %v", code, err)
				}
				return got
			}
			write := func(v, index int) (int, []byte) {
				return doJSONH(t, http.MethodPut, progressURL, token, mustJSON(t, map[string]any{"chapter_index": index, "char_offset": 17, "chapter_ratio": .25, "chapter_title": "第一章 暮雨", "normalized_title": textnorm.NormalizeChapter("第一章 暮雨"), "device_id": "synthetic-reader", "client_updated_at": "2025-01-01T00:00:00Z"}), map[string]string{"If-Match": fmt.Sprintf("\"%d\"", v)})
			}
			if tc.save {
				if status, data := write(1, 0); status != 200 {
					t.Fatalf("seed save %d %s", status, data)
				}
			}
			status, body := doJSON(t, http.MethodPost, bookURL+"/bookmarks", token, mustJSON(t, map[string]any{"chapter_index": 1, "char_offset": 4, "chapter_title": "书签原题", "note": "保留注释", "excerpt": "保留摘录"}))
			var bookmark api.Bookmark
			if err := json.Unmarshal(body, &bookmark); err != nil || status != 201 || bookmark.Id == uuid.Nil {
				t.Fatalf("bookmark seed %d %v", status, err)
			}
			before := read()
			mock.Set(catalog, page(tc.order))
			status, newTOC := getChapters(t, base, token, book.String(), "?refresh=true")
			if status != 200 || newTOC.Total != 3 || newTOC.Items[tc.newIndex].Url != origin+"/c/a" {
				t.Fatalf("TOC refresh %d %+v", status, newTOC)
			}
			after := read()
			var iv, offset, vers int
			var changedAt time.Time
			err := db.QueryRow(t.Context(), "select chapter_index,char_offset,version,server_updated_at from reading_progress where book_id=$1 and user_id=$2", book, uid).Scan(&iv, &offset, &vers, &changedAt)
			if err != nil || iv != after.ChapterIndex || offset != after.CharOffset || vers != after.Version {
				t.Fatalf("progress DB read %d/%d/%d err=%v", iv, offset, vers, err)
			}
			var idx, markOffset int
			var originalTitle, note, excerpt string
			err = db.QueryRow(t.Context(), "select chapter_index,char_offset,chapter_title,note,excerpt from bookmarks where id=$1 and book_id=$2 and user_id=$3", bookmark.Id, book, uid).Scan(&idx, &markOffset, &originalTitle, &note, &excerpt)
			if err != nil || idx != tc.bookmarkIndex || markOffset != 4 || originalTitle != "书签原题" || note != "保留注释" || excerpt != "保留摘录" {
				t.Fatalf("bookmark drift %d/%d %q %q %q err=%v", idx, markOffset, originalTitle, note, excerpt, err)
			}
			if tc.save {
				if after.CharOffset != 17 || after.ChapterRatio != before.ChapterRatio || opt06Text(after.ChapterTitle) != opt06Text(before.ChapterTitle) || opt06Text(after.NormalizedTitle) != opt06Text(before.NormalizedTitle) || opt06Text(after.DeviceId) != opt06Text(before.DeviceId) || !after.ClientUpdatedAt.Equal(*before.ClientUpdatedAt) {
					t.Fatalf("saved resume fields changed: before=%+v after=%+v", before, after)
				}
				if tc.versionDelta == 0 && (!equalProgressNumber(after.ProgressPercent, before.ProgressPercent) || before.ServerUpdatedAt == nil || !changedAt.Equal(*before.ServerUpdatedAt)) {
					t.Errorf("OPT08_REORDER_REJECTED_STABLE_RESUME: unchanged position received new percent or server timestamp")
				}
			}
			if after.ChapterIndex != tc.newIndex || after.Version != before.Version+tc.versionDelta {
				t.Errorf("OPT08_REORDER_REJECTED_STABLE_RESUME: progress version %d -> %d expected +%d", before.Version, after.Version, tc.versionDelta)
			}
			status, raw := doJSON(t, http.MethodGet, base+"/books", token, nil)
			var shelf struct {
				Items []api.Book `json:"items"`
			}
			if err := json.Unmarshal(raw, &shelf); err != nil || status != 200 || len(shelf.Items) != 1 || shelf.Items[0].Progress == nil || shelf.Items[0].Progress.Version != after.Version {
				t.Fatalf("bookshelf resume drift %d %v %s", status, err, raw)
			}
			status, chapter := getContent(t, base, token, book.String(), fmt.Sprintf("?chapter_index=%d", after.ChapterIndex))
			if status != 200 || chapter.Content != "仍为暮雨正文。" {
				t.Fatalf("read resolved content %d %q", status, chapter.Content)
			}
			status, result := write(before.Version, tc.newIndex)
			want := 200
			if tc.stale {
				want = 409
			}
			if status != want {
				t.Errorf("OPT08_REORDER_REJECTED_STABLE_RESUME: client save with previous version gave %d want %d (%s)", status, want, result)
			}
		})
	}
}
