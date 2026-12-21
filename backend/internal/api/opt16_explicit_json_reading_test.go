//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT16ExplicitJSONReadingContent(t *testing.T) {
	for _, tc := range []struct {
		name, body, after, rule, pageRule, want string
		status                                  int
	}{
		{"json_paragraph_list", `{"lines":["第一段。","第二段。"]}`, "", "$.lines[*]", "", "第一段。\n第二段。", http.StatusOK},
		{"json_legacy_rule_with_pagination", `{"lines":["上页。"],"next":"/part2"}`, `{"lines":["下页。"]}`, "@Json:$.lines[*]", "$.next", "上页。\n下页。", http.StatusOK},
		{"html_control", `<article id="text"><p>既有网页正文。</p></article>`, "", "#text@text", "", "既有网页正文。", http.StatusOK},
		{"incomplete_json_control", `{"lines":["半页。"]`, "", "$.lines[*]", "", "", http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://explicit-json-chapter.fixture.invalid"
			mock := newTOCMock(map[string]string{
				origin + "/toc":     tocPage(false, []string{"/content"}, ""),
				origin + "/content": tc.body,
				origin + "/part2":   tc.after,
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pw := seedUser(t, db)
			token := login(t, base, user, pw)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", tc.rule, tc.pageRule))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, origin+"/toc", tc.name)
			status, body := getContent(t, base, token, book.String(), "?chapter_index=0")
			if status != tc.status || (status == http.StatusOK && body.Content != tc.want) {
				t.Fatalf("OPT16_EXPLICIT_JSON_READING: HTTP=%d body=%q want %d %q", status, body.Content, tc.status, tc.want)
			}
			if status == http.StatusOK {
				status, body = getContent(t, base, token, book.String(), "?chapter_index=0")
				if status != http.StatusOK || !body.Cached || body.Content != tc.want {
					t.Fatalf("cached HTTP=%d cached=%v body=%q", status, body.Cached, body.Content)
				}
			}
		})
	}
}
