//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11SearchExplicitThousandsUnit(t *testing.T) {
	const origin = "https://opt11-thousand.fixture.invalid"
	for _, tc := range []struct {
		name, count string
		detail      bool
		want        int
	}{
		{"explicit_thousands_list", "2.5千字", false, 2500},
		{"explicit_thousands_detail", "0.001 千", true, 1},
		{"invalid_fraction_control", "0.0001千字", true, 0},
		{"invalid_range_control", "1-2千字", false, 0},
		{"simplified-control", "1.25万字", true, 12500},
		{"precision-control", "1.23456萬字", false, 0},
		{"range-control", "1-2萬字", true, 0},
		{"overflow-control", "999999999999999999999999萬字", false, 0},
		{"plain-control", "1234字", false, 1234},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "<article><a href='/book'>Harbor</a><small>" + tc.count + "</small></article>"
			if tc.detail {
				body = "<h1>Harbor</h1><small>" + tc.count + "</small>"
			}
			mock := newTOCMock(map[string]string{origin + "/search?searchKey=Harbor&page=1": body})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, `{"search":{"searchUrl":"/search","bookList":"article","name":"a@text","bookUrl":"a@href","wordCount":"small@text"},"bookInfo":{"name":"h1@text","wordCount":"small@text"}}`)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusOK || got.Total != 1 || len(got.Groups) != 1 || len(got.Groups[0].Items) != 1 || len(got.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search fixture status=%d requests=%d err=%v: %s", status, mock.Count(), err, raw)
			}
			row := got.Groups[0].Items[0]
			if row.SourceId != src || row.Name != "Harbor" {
				t.Fatalf("unexpected search result: %s", raw)
			}
			if tc.want == 0 {
				if row.WordCount != nil {
					t.Fatalf("malformed or absent count must be null: %s", raw)
				}
				return
			}
			if row.WordCount == nil || *row.WordCount != tc.want {
				t.Fatalf("OPT11_THOUSAND_WORD_COUNT: want %d: %s", tc.want, raw)
			}
		})
	}
}
