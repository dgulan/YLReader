//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT04SearchDetailKind(t *testing.T) {
	for _, tc := range []struct {
		name, body, detail, kind string
	}{
		{"structured_detail", "<h1>Harbor Story</h1><span class='category'>Adventure</span>", "\"bookInfo\":{\"name\":\"h1@text\",\"kind\":\".category@text\"}", "Adventure"},
		{"legacy_detail", "<h1>Harbor Story</h1><span class='category'>Mystery</span>", "\"ruleBookInfo\":{\"name\":\"h1@text\",\"kind\":\".category@text\"}", "Mystery"},
		{"optional_absent", "<h1>Harbor Story</h1>", "\"bookInfo\":{\"name\":\"h1@text\"}", ""},
		{"ordinary_list", "<div class='book'><a class='name' href='/book'>Harbor Story</a><span class='category'>History</span></div>", "\"bookInfo\":{\"name\":\"h1@text\",\"kind\":\".category@text\"}", "History"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt04-kind.fixture.invalid"
			const target = origin + "/search?searchKey=Harbor&page=1"
			mock := newTOCMock(map[string]string{target: tc.body})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, pool)
			token := login(t, base, name, pass)
			rules := fmt.Sprintf("{\"search\":{\"searchUrl\":%q,\"bookList\":\"div.book\",\"name\":\".name@text\",\"bookUrl\":\".name@href\",\"kind\":\".category@text\"},%s}", origin+"/search", tc.detail)
			src := seedSource(t, pool, uid, origin, rules)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusOK || got.Total != 1 || len(got.Groups) != 1 || len(got.Groups[0].Items) != 1 || len(got.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search control failed: HTTP=%d parse=%v requests=%d body=%s", status, err, mock.Count(), raw)
			}
			item := got.Groups[0].Items[0]
			expectedURL := target
			if tc.name == "ordinary_list" {
				expectedURL = origin + "/book"
			}
			if item.Name != "Harbor Story" || item.SourceId != src || item.BookUrl != expectedURL {
				t.Fatalf("unexpected selected result: %s", raw)
			}
			if tc.kind == "" {
				if item.Kind != nil {
					t.Fatalf("unconfigured classification should remain absent: %s", raw)
				}
			} else if item.Kind == nil || *item.Kind != tc.kind {
				t.Fatalf("SEARCH_DETAIL_KIND: expected %q in established kind field, got %s", tc.kind, raw)
			}
		})
	}
}
