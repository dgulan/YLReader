//go:build integration

package api_test

import (
	"net/http"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

func TestOPT16OnlineHeadingBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, markup, want string }{
		{"heading_before_and_after_paragraph", `<p>上节。</p><h2>小标题</h2><p>下一段。</p>`, "上节。\n小标题\n下一段。"},
		{"adjacent_headings", `<h3 class="entry">章内标题</h3><h4>副标题</h4><div>作品正文。</div>`, "章内标题\n副标题\n作品正文。"},
		{"existing_line_break_control", "<h2>标题</h2>\n<p>正文。</p>", "标题\n正文。"},
		{"inline_control", `<span>前</span><em>后</em>`, "前后"},
		{"custom_tag_control", `<p>甲</p><h2-label>乙</h2-label>`, "甲乙"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const host = "https://body-heading.fixture.invalid"
			mock := newTOCMock(map[string]string{host + "/toc": tocPage(false, []string{"/one"}, ""), host + "/one": "<article>" + tc.markup + "</article>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, password := seedUser(t, db)
			token := login(t, base, user, password)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "article@html", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/toc", "标题边界样书")
			for pass := 0; pass < 2; pass++ {
				status, got := getContent(t, base, token, book.String(), "?chapter_index=0")
				if status != http.StatusOK || got.Cached != (pass == 1) {
					t.Fatalf("pass=%d HTTP=%d cached=%v", pass, status, got.Cached)
				}
				if got.Content != tc.want || got.WordCount != utf8.RuneCountInString(tc.want) {
					t.Fatalf("OPT16_ONLINE_HEADINGS: pass=%d body=%q count=%d want=%q", pass, got.Content, got.WordCount, tc.want)
				}
			}
		})
	}
}
