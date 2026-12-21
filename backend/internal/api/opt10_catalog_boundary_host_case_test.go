//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"net/http"
	"testing"
)

func TestOPT10CatalogBoundaryHostCaseKeepsExistingBody(t *testing.T) {
	const host = "https://opt10-case-boundary.fixture.invalid"
	const catalog = host + "/book"
	const page = host + "/chapter/01.html"
	const following = host + "/chapter/02.html"
	const tail = host + "/chapter/01-2.html"
	for _, c := range []struct {
		name, next               string
		paginated, hit, withTail bool
	}{
		{"host_case_variant", "https://OPT10-CASE-BOUNDARY.fixture.invalid/chapter/02.html", true, true, true},
		{"query_changes_identity", following + "?chapter=new", true, false, true},
		{"known_next_is_old_continuation", tail, true, false, false},
		{"unpaged_control", "https://OPT10-CASE-BOUNDARY.fixture.invalid/chapter/02.html", false, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			toc := func(next string) string { return tocPage(false, []string{page, next}, "") }
			link := ""
			if c.paginated {
				link = "<a rel='next' href='01-2.html'>下一页</a>"
			}
			mock := newTOCMock(map[string]string{catalog: toc(following), page: "<p id='content'>前段正文。</p>" + link, tail: "<p id='content'>次段正文。</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, catalog, "目录主机大小写")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			initial := "前段正文。"
			if c.paginated {
				initial += "\n次段正文。"
			}
			if code, out := read(); code != 200 || out.Cached || out.Content != initial {
				t.Fatalf("initial %d %+v", code, out)
			}
			if code, out := read(); code != 200 || !out.Cached || out.Content != initial {
				t.Fatalf("baseline hot %d %+v", code, out)
			}
			mock.Set(catalog, toc(c.next))
			if code, list := getChapters(t, base, token, book.String(), "?refresh=true"); code != 200 || list.Total != 2 || list.Items[1].Url != c.next {
				t.Fatalf("directory %d %+v", code, list)
			}
			var actualURL string
			if err := db.QueryRow(t.Context(), "select url from chapters where book_id=$1 and source_id=$2 and chapter_index=1", book, src).Scan(&actualURL); err != nil || actualURL != c.next {
				t.Fatalf("persisted %q %v", actualURL, err)
			}
			n := mock.Count()
			s, out := read()
			want := "前段正文。"
			extra := 0
			if c.withTail {
				want += "\n次段正文。"
			}
			if !c.hit {
				extra = 1
				if c.withTail {
					extra++
				}
			}
			if s != http.StatusOK || out.Cached != c.hit || out.Content != want || out.NextChapterIndex == nil || *out.NextChapterIndex != 1 || mock.Count()-n != extra {
				t.Fatalf("OPT10_BOUNDARY_CASE_CACHE_MISS: HTTP=%d hit=%t body=%q new calls=%v, want %t %q %d", s, out.Cached, out.Content, mock.Calls()[n:], c.hit, want, extra)
			}
		})
	}
}
