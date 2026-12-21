//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT08OnlineTightNumericComparisons(t *testing.T) {
	const origin = "https://opt08-tight-math.fixture.invalid"
	const url = origin + "/chapter"
	for _, tc := range []struct{ name, html, want string }{
		{"tight_digits", "条件：2&lt;5 并且 8&gt;3。", "条件：2<5 并且 8>3。"},
		{"tight_fullwidth_digits", "条件：２&lt;５、８&gt;３。", "条件：２<５、８>３。"},
		{"spaced_control", "条件：2 &lt; 5 并且 8 &gt; 3。", "条件：2 < 5 并且 8 > 3。"},
		{"escaped_markup_control", "注：&lt;i&gt;铅笔&lt;/i&gt;&lt;br/&gt;后续。", "注：铅笔\n后续。"},
		{"inline_control", "故事<em>继续</em>了。", "故事继续了。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{origin + "/book": tocPage(false, []string{"/chapter"}, ""), url: "<p id='content'>" + tc.html + "</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, origin+"/book", "阅读比较条件")
			code, out := getContent(t, base, token, book.String(), "?chapter_index=0")
			if code != http.StatusOK {
				t.Fatalf("reader fixture HTTP=%d", code)
			}
			if out.Content != tc.want {
				t.Fatalf("OPT08_TIGHT_NUMERIC_COMPARISON: got=%q want=%q", out.Content, tc.want)
			}
		})
	}
}
