//go:build integration

package api_test

import (
	"net/http"
	"testing"
)

func TestOPT05OnlineContentComparisons(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"less_and_greater", "顺序：2 &lt; 5 并且 8 &gt; 3。", "顺序：2 < 5 并且 8 > 3。"},
		{"inline_spans", "故事<em>继续</em>了。", "故事继续了。"},
		{"source_markup_cleanup", "注解：&lt;i&gt;铅笔&lt;/i&gt;&lt;br/&gt;后续。", "注解：铅笔\n后续。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt05-math.fixture.invalid"
			const contentURL = origin + "/chapter"
			mock := newTOCMock(map[string]string{contentURL: "<p id='content'>" + tc.input + "</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pw := seedUser(t, db)
			token := login(t, base, name, pw)
			src := seedSource(t, db, uid, origin, contentRulesJSON("li", "a@text", "a@href", "", "", "#content@text", ""))
			status, book := createBook(t, base, token, "Comparison witness", src, origin+"/book")
			if status != http.StatusCreated {
				t.Fatalf("create: %d", status)
			}
			execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'Chapter 1','n:1',$3,'comparison-witness')", book.ID, src, contentURL)
			status, view := getContent(t, base, token, book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK || view.Content != tc.want {
				t.Fatalf("ONLINE_COMPARISON: status=%d got=%q want=%q", status, view.Content, tc.want)
			}
		})
	}
}
