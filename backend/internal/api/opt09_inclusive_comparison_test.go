//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"testing"
)

func TestOPT09OnlineInclusiveComparisonIsNotMarkup(t *testing.T) {
	const host = "https://opt09-inclusive-comparison.fixture.invalid"
	const chapter = host + "/chapter"
	for _, c := range []struct{ name, encoded, want string }{
		{"integer_inclusive", "条件：2&lt;=5 且 8&gt;=3。", "条件：2<=5 且 8>=3。"},
		{"negative_decimal_inclusive", "边界：-3.5&lt;=-1 且 0&gt;=-2。", "边界：-3.5<=-1 且 0>=-2。"},
		{"strict_digit_control", "条件：2&lt;5 且 8&gt;3。", "条件：2<5 且 8>3。"},
		{"unicode_sign_control", "条件：2≤5 且 8≥3。", "条件：2≤5 且 8≥3。"},
		{"escaped_real_tags", "注：&lt;i&gt;内文&lt;/i&gt;&lt;br&gt;次行。", "注：内文\n次行。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{chapter}, ""), chapter: "<p id='content'>" + c.encoded + "</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "比较式正文")
			for i := 0; i < 2; i++ {
				code, out := getContent(t, base, token, book.String(), "?chapter_index=0")
				if code != 200 || out.Cached != (i == 1) {
					t.Fatalf("fixture content %d %t", code, out.Cached)
				}
				if out.Content != c.want {
					t.Fatalf("OPT09_INCLUSIVE_OPERATOR_REMOVED: got %q want %q", out.Content, c.want)
				}
			}
		})
	}
}
