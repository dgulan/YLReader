//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT04SearchWordCountUnitSpacing(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		detail      bool
		want        int
	}{
		{"list_integer_space", "2120 字", false, 2120},
		{"detail_decimals_separated", "1.2500　万 字", true, 12500},
		{"normal_compact_count", "1.2500万字", false, 12500},
		{"malformed_split_decimal", "1. 25 万字", true, 0},
		{"beyond_exact_precision", "1.23456万字", false, 0},
		{"unsupported_zero", "0字", true, 0},
		{"overflow_count", "999999999999999999999万字", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt04-units.fixture.invalid"
			const target = origin + "/search?searchKey=Harbor&page=1"
			html := fmt.Sprintf("<div class='book'><a class='name' href='/book'>Harbor Story</a><span class='count'>%s</span></div>", tc.value)
			if tc.detail {
				html = fmt.Sprintf("<h1>Harbor Story</h1><span class='count'>%s</span>", tc.value)
			}
			mock := newTOCMock(map[string]string{target: html})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pw := seedUser(t, db)
			token := login(t, base, name, pw)
			_ = seedSource(t, db, uid, origin, fmt.Sprintf(`{"search":{"searchUrl":%q,"bookList":"div.book","name":".name@text","bookUrl":".name@href","wordCount":".count@text"},"bookInfo":{"name":"h1@text","wordCount":".count@text"}}`, origin+"/search"))
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var out api.SearchResponse
			if err := json.Unmarshal(raw, &out); err != nil || status != http.StatusOK || out.Total != 1 || len(out.Groups) != 1 || len(out.Groups[0].Items) != 1 || len(out.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search %d %v: %s", status, err, raw)
			}
			item := out.Groups[0].Items[0]
			if (tc.want == 0 && item.WordCount != nil) || (tc.want != 0 && (item.WordCount == nil || *item.WordCount != tc.want)) {
				t.Fatalf("SEARCH_COUNT_UNITS: expected %d (0 means omitted); response=%s", tc.want, raw)
			}
		})
	}
}
