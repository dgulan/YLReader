//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"testing"
)

func TestOPT09OnlineParagraphGapsIgnoreTrailingHorizontalSpace(t *testing.T) {
	const host = "https://opt09-paragraph-gap.fixture.invalid"
	const page = host + "/chapter"
	for _, c := range []struct{ name, markup, want string }{
		{"whitespace_only_lines", "一段。<br/> \t<br/> \t<br/>二段。", "一段。\n\n二段。"},
		{"space_separates_long_line_runs", "一段。<br/><br/> <br/><br/>二段。", "一段。\n\n二段。"},
		{"empty_line_control", "一段。<br/><br/><br/>二段。", "一段。\n\n二段。"},
		{"line_indent_control", "上行。 \t<br/>  下行。", "上行。\n  下行。"},
		{"single_blank_control", "一段。<br/> \t<br/>二段。", "一段。\n\n二段。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{page}, ""), page: "<div id='content'>" + c.markup + "</div>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@html", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "阅读空行对照")
			for i := 0; i < 2; i++ {
				code, out := getContent(t, base, token, book.String(), "?chapter_index=0")
				if code != 200 || out.Cached != (i == 1) {
					t.Fatalf("fixture read %d %+v", code, out)
				}
				if out.Content != c.want {
					t.Fatalf("OPT09_PARAGRAPH_GAP_FROM_SPACES: got %q want %q", out.Content, c.want)
				}
			}
		})
	}
}
