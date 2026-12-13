//go:build integration

package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestOPT08ContentCacheFollowsCatalogBoundary(t *testing.T) {
	const origin = "https://opt08-catalog-boundary.fixture.invalid"
	const toc = origin + "/book"
	const first = origin + "/chap/01.html"
	const tail = origin + "/chap/01-2.html"
	const other = origin + "/chap/02.html"
	for _, tc := range []struct {
		name                string
		before, after, next string
		initial, final      bool
		changed             bool
	}{
		{"continuation_becomes_next_chapter", other, tail, "<a rel='next' href='01-2.html'>下一页</a>", true, false, true},
		{"old_next_becomes_continuation", tail, other, "<a rel='next' href='01-2.html'>下一页</a>", false, true, true},
		{"same_catalog_keeps_cache", other, other, "<a rel='next' href='01-2.html'>下一页</a>", true, true, false},
		{"nonpaginated_keeps_cache", other, tail, "", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := func(n string) string {
				return tocPage(false, []string{"/chap/01.html", strings.TrimPrefix(n, origin)}, "")
			}
			mock := newTOCMock(map[string]string{toc: dir(tc.before), first: "<p id='content'>首段</p>" + tc.next, tail: "<p id='content'>待识别片段</p>", other: "<p id='content'>下一章</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, "待核验目录书")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			body := func(with bool) string {
				if with {
					return "首段\n待识别片段"
				}
				return "首段"
			}
			if code, result := read(); code != http.StatusOK || result.Cached || result.Content != body(tc.initial) {
				t.Fatalf("fixture cold %d %+v", code, result)
			}
			if code, result := read(); code != http.StatusOK || !result.Cached || result.Content != body(tc.initial) {
				t.Fatalf("fixture hit %d %+v", code, result)
			}
			mock.Set(toc, dir(tc.after))
			code, result := getChapters(t, base, token, book.String(), "?refresh=true")
			if code != http.StatusOK || len(result.Items) != 2 || result.Items[0].Url != first || result.Items[1].Url != tc.after {
				t.Fatalf("fixture TOC refresh %d %+v", code, result)
			}
			var persisted string
			if err := db.QueryRow(t.Context(), "select url from chapters where book_id=$1 and source_id=$2 and chapter_index=1", book, src).Scan(&persisted); err != nil || persisted != tc.after {
				t.Fatalf("TOC readback %q %v", persisted, err)
			}
			n := mock.Count()
			code, out := read()
			var wantCalls []string
			if tc.changed {
				wantCalls = append(wantCalls, first)
				if tc.final {
					wantCalls = append(wantCalls, tail)
				}
			}
			if code != 200 || out.Cached == tc.changed || out.Content != body(tc.final) || !slices.Equal(mock.Calls()[n:], wantCalls) {
				t.Fatalf("OPT08_STALE_CATALOG_BOUNDARY: status=%d cached=%t content=%q urls=%q expected=%q urls=%q", code, out.Cached, out.Content, mock.Calls()[n:], body(tc.final), wantCalls)
			}
			if code, out := read(); code != 200 || !out.Cached || out.Content != body(tc.final) {
				t.Fatalf("refilled cache mismatch %d %+v", code, out)
			}
		})
	}
}
