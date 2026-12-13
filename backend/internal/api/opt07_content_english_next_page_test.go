//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestOPT07EnglishContentPageLabels(t *testing.T) {
	const origin = "https://opt07-page.example.com"
	const book = origin + "/book/toc.html"
	const first = origin + "/book/ch0.html?edition=1"
	const continuation = origin + "/book/ch0-2.html?edition=1"
	const wrongQuery = origin + "/book/ch0-2.html?edition=2"
	for _, tc := range []struct {
		name, link, marker string
	}{
		{"visible_next_page", `<div class="prenext"><a href="ch0-2.html?edition=1"> NEXT <span> PAGE </span></a></div>`, "Second portion."},
		{"explicit_next_chapter", `<a rel="next" href="ch0-2.html?edition=1">Next chapter</a>`, ""},
		{"unchanged_query_guard", `<div class="prenext"><a href="ch0-2.html?edition=2">Next page</a></div>`, ""},
		{"unchanged_chinese_page", `<div class="prenext"><a href="ch0-2.html?edition=1">下一页</a></div>`, "Second portion."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{
				book:         tocPage(false, []string{"/book/ch0.html?edition=1", "/book/ch1.html"}, ""),
				first:        `<div id="body"><p>First portion.</p></div>` + tc.link,
				continuation: `<div id="body"><p>Second portion.</p></div>`,
				wrongQuery:   `<div id="body"><p>Wrong edition.</p></div>`,
			})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			user, name, password := seedUser(t, pool)
			token := login(t, base, name, password)
			src := seedSource(t, pool, user, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#body@html", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, book, "OPT07 page "+tc.name)
			status, resp := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if status != http.StatusOK || !strings.Contains(resp.Content, "First portion.") {
				t.Fatalf("primary page status=%d content=%q", status, resp.Content)
			}
			got := strings.Contains(resp.Content, "Second portion.")
			if got != (tc.marker != "") || strings.Contains(resp.Content, "Wrong edition.") {
				t.Fatalf("English pagination did not retain the correct pages: content=%q second=%v", resp.Content, tc.marker != "")
			}
		})
	}
}
