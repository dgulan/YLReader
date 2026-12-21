//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestOPT15SequentialHTMContentPage(t *testing.T) {
	const host = "https://legacy-htm.fixture.invalid"
	const toc = host + "/toc"
	for _, tc := range []struct {
		name, extension, linkPath, label string
		keep                             bool
	}{
		{"htm_chinese_next_page", ".htm", "/chapter-2.htm?edition=1", "下一页", true},
		{"htm_english_next_page", ".htm", "/chapter-2.htm?edition=1", "Next page", true},
		{"html_control", ".html", "/chapter-2.html?edition=1", "下一页", true},
		{"htm_next_chapter_control", ".htm", "/chapter-2.htm?edition=1", "下一章", false},
		{"wrong_extension_control", ".htm", "/chapter-2.html?edition=1", "下一页", false},
		{"wrong_query_control", ".htm", "/chapter-2.htm?edition=2", "下一页", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chapter := "/chapter" + tc.extension + "?edition=1"
			first, follow := host+chapter, host+tc.linkPath
			mock := newTOCMock(map[string]string{
				toc:    tocPage(false, []string{chapter, "/other"}, ""),
				first:  fmt.Sprintf(`<div id="body">起句。</div><div class="prenext"><a href="%s">%s</a></div>`, tc.linkPath, tc.label),
				follow: `<div id="body">续句。</div>`,
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pw := seedUser(t, db)
			tok := login(t, base, user, pw)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#body@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, tok, &book, src, toc, tc.name)
			n := mock.Count()
			status, content := getContent(t, base, tok, book.String(), "?chapter_index=0")
			want, calls := "起句。", []string{first}
			if tc.keep {
				want += "\n续句。"
				calls = append(calls, follow)
			}
			if status != http.StatusOK || content.Content != want || !slices.Equal(mock.Calls()[n:], calls) {
				t.Fatalf("OPT15_HTM_CONTENT: HTTP=%d body=%q calls=%v want %q %v", status, content.Content, mock.Calls()[n:], want, calls)
			}
		})
	}
}
