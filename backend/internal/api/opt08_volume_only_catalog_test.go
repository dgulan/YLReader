//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"yreader/backend/internal/api"
)

func TestOPT08TOCVolumeOnlyIsNotReadableDirectory(t *testing.T) {
	const origin = "https://opt08-volume-only.fixture.invalid"
	const p1 = origin + "/book"
	const p2 = origin + "/book-next"
	const vol = "<li><span class='flag'>1</span><a>卷名</a></li>"
	const chapter = "<li><a href='/chapter'>第一章 正文</a></li>"
	for _, tc := range []struct {
		name, one, two string
		ok             bool
	}{
		{"volume_only", vol, "", false},
		{"volume_only_over_two_pages", vol, vol, false},
		{"volume_then_readable", vol, chapter, true},
		{"readable_then_volume", chapter, vol, true},
		{"empty_control", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			render := func(rows, next string) string {
				out := "<ul class='list'>" + rows + "</ul>"
				if next != "" {
					out += "<a class='next' href='" + next + "'>下一页</a>"
				}
				return out
			}
			next := ""
			if tc.two != "" {
				next = p2
			}
			mock := newTOCMock(map[string]string{p1: render(tc.one, next), p2: render(tc.two, "")})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.TOC = d.TOC.WithSleep(func(context.Context, time.Duration) error { return nil }) })
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, tocRulesJSON("ul.list li", "a@text", "a@href", "span.flag@text", "a.next@href"))
			code, book := createBook(t, base, token, "合成目录", src, p1)
			if code != http.StatusCreated {
				t.Fatalf("book creation %d", code)
			}
			st, body := doJSON(t, http.MethodGet, base+"/books/"+book.ID.String()+"/chapters", token, nil)
			var count int
			var synced *time.Time
			err := db.QueryRow(t.Context(), "select (select count(*) from chapters where book_id=$1),last_synced_at from book_source_mappings where book_id=$1 and source_id=$2", book.ID, src).Scan(&count, &synced)
			if err != nil {
				t.Fatal(err)
			}
			if tc.ok {
				var catalog api.ChapterList
				if err := json.Unmarshal(body, &catalog); err != nil || st != 200 || catalog.Total != 1 || len(catalog.Items) != 2 || count != 2 || synced == nil {
					t.Fatalf("mixed booklet output %d %v %s", st, err, body)
				}
				return
			}
			var problem struct {
				Error struct{ Code string } `json:"error"`
			}
			err = json.Unmarshal(body, &problem)
			if err != nil || st != 422 || problem.Error.Code != "rule_execution_failed" || count != 0 || synced != nil || strings.Contains(string(body), origin) {
				t.Fatalf("OPT08_EMPTY_READABLE_CATALOG_PUBLISHED: status=%d count=%d synced=%t body=%s", st, count, synced != nil, body)
			}
		})
	}
}
