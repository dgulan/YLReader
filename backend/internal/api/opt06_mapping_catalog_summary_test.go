//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
)

func TestOpt06MappingCatalogSummary(t *testing.T) {
	const active = "https://current-mapping.fixture.invalid"
	const alternate = "https://other-mapping.fixture.invalid"
	const rules = `{"toc":{"chapterList":"ul.list li","chapterName":"a@text","chapterUrl":"a@href","isVolume":"span.flag@text"}}`
	for _, tc := range []struct {
		name    string
		standby bool
	}{
		{"current_binding", false},
		{"standby_preview", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin := active
			if tc.standby {
				origin = alternate
			}
			mock := newTOCMock(map[string]string{origin + "/dir": tocPage(true, []string{"/a", "/b"}, "")})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			activeSource := seedSource(t, pool, uid, active, rules)
			status, book := createBook(t, base, token, "候选源目录摘要"+tc.name, activeSource, active+"/book")
			if status != http.StatusCreated {
				t.Fatalf("create %d", status)
			}
			target := activeSource
			var selected, untouched uuid.UUID
			seed := func(detail, dir string) (id uuid.UUID) {
				t.Helper()
				if err := pool.QueryRow(t.Context(), `INSERT INTO book_source_mappings(book_id,source_id,book_url,toc_url,sync_status,total_chapters,latest_chapter_title) VALUES($1,$2,$3,$4,'pending',42,'既有独立摘要') RETURNING id`, book.ID, target, detail, dir).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return
			}
			if tc.standby {
				target = seedSource(t, pool, uid, alternate, rules)
				untouched = seed(origin+"/unused", origin+"/never")
				selected = seed(origin+"/book", origin+"/dir")
			} else {
				if err := pool.QueryRow(t.Context(), `UPDATE book_source_mappings SET toc_url=$3 WHERE book_id=$1 AND source_id=$2 RETURNING id`, book.ID, target, origin+"/dir").Scan(&selected); err != nil {
					t.Fatal(err)
				}
				untouched = seed(origin+"/unused", origin+"/never")
			}
			before := mock.Count()
			status, list := getChapters(t, base, token, book.ID.String(), "?refresh=true&source_id="+target.String())
			if status != http.StatusOK || len(list.Items) != 3 || !list.Items[0].IsVolume || mock.Count()-before != 1 || mock.Calls()[before] != origin+"/dir" {
				t.Fatalf("unexpected directory %d %+v", status, list)
			}
			status, raw := doJSON(t, http.MethodGet, base+"/books/"+book.ID.String()+"/mappings", token, nil)
			var rows []api.BookSourceMapping
			if err := json.Unmarshal(raw, &rows); err != nil || status != http.StatusOK {
				t.Fatalf("mappings %d %v %s", status, err, raw)
			}
			found := map[uuid.UUID]api.BookSourceMapping{}
			for _, row := range rows {
				found[row.Id] = row
			}
			wantStatus := "active"
			wantBookCount := 2
			if tc.standby {
				wantStatus = "pending"
				wantBookCount = 0
			}
			chosen, ok := found[selected]
			if !ok || chosen.LastSyncedAt == nil || string(chosen.SyncStatus) != wantStatus {
				t.Fatalf("selected identity/status unexpected: %s", raw)
			}
			if chosen.TotalChapters == nil || *chosen.TotalChapters != 2 || chosen.LatestChapterTitle == nil || *chosen.LatestChapterTitle != "第2章 标题2" {
				t.Errorf("STALE_MAPPING_SUMMARY: response %s", raw)
			}
			if n := dbInt(t, pool, `SELECT total_chapters FROM book_source_mappings WHERE id=$1`, selected); n != 2 {
				t.Errorf("STALE_MAPPING_ROW: count=%d", n)
			}
			other, ok := found[untouched]
			if !ok || other.LastSyncedAt != nil || other.TotalChapters == nil || *other.TotalChapters != 42 || other.LatestChapterTitle == nil || *other.LatestChapterTitle != "既有独立摘要" || string(other.SyncStatus) != "pending" {
				t.Fatalf("unfetched row changed: %s", raw)
			}
			if n := dbInt(t, pool, `SELECT total_chapters FROM books WHERE id=$1 AND user_id=$2`, book.ID, uid); n != wantBookCount {
				t.Fatalf("book count=%d want=%d", n, wantBookCount)
			}
		})
	}
}
