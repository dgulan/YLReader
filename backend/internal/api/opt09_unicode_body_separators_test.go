//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"testing"
)

func TestOPT09ReaderPreservesUnicodeLineAndParagraphSeparators(t *testing.T) {
	const host = "https://opt09-unicode-line.fixture.invalid"
	const target = host + "/chapter"
	for _, c := range []struct{ name, markup, want string }{
		{"literal_line_separator", "雪落。\u2028灯亮。", "雪落。\n灯亮。"},
		{"entity_paragraph_separator", "要上卷。&#x2029;开新卷。", "要上卷。\n\n开新卷。"},
		{"mixed_line_and_paragraph", "先。&#8232;行。&#8233;尾。", "先。\n行。\n\n尾。"},
		{"real_paragraph_control", "先。<br/>尾。", "先。\n尾。"},
		{"zero_width_not_a_separator", "前\u200b后", "前\u200b后"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{target}, ""), target: "<div id='content'>" + c.markup + "</div>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			id, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			rule := "div#content@text"
			if c.name == "real_paragraph_control" {
				rule = "div#content@html"
			}
			src := seedSource(t, db, id, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", rule, ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "阅读分段字符")
			for i := 0; i < 2; i++ {
				code, out := getContent(t, base, token, book.String(), "?chapter_index=0")
				if code != 200 || out.Cached != (i == 1) {
					t.Fatalf("fixture reader %d %+v", code, out)
				}
				if out.Content != c.want {
					t.Fatalf("OPT09_UNICODE_SEPARATOR_NOT_VISIBLE: got %q want %q", out.Content, c.want)
				}
			}
		})
	}
}
