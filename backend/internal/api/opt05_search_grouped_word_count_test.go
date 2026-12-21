//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT05SearchGroupedWordCount(t *testing.T) {
	const origin = "https://opt05-count.fixture.invalid"
	for _, tc := range []struct {
		name, count string
		detail      bool
		want        int
	}{
		{"ascii-list", "1,234,567", false, 1234567},
		{"fullwidth-detail", "23，456字", true, 23456},
		{"plain", "1234字", false, 1234},
		{"scaled", "1.25万字", true, 12500},
		{"wrong-group", "1,23", false, 0},
		{"mixed-separators", "1,234，567字", true, 0},
		{"range", "1,234-1,567", false, 0},
		{"overflow", "999,999,999,999,999,999,999", false, 0},
		{"missing", "", true, 0},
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
				t.Fatalf("GROUPED_WORD_COUNT: want %d: %s", tc.want, raw)
			}
		})
	}
}
