//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT08SearchDNSCaseIsSameDocument(t *testing.T) {
	const origin = "https://opt08-search-document.fixture.invalid"
	const target = origin + "/search?searchKey=Harbor&page=1"
	upper := strings.Replace(target, "opt08-search-document", "OPT08-SEARCH-DOCUMENT", 1)
	for _, tc := range []struct {
		name, final, title string
		want               int
	}{
		{"dns_case", upper, "Welcome", 0},
		{"dns_case_and_fragment", upper + "#top", "Welcome", 0},
		{"matching_title", upper + "#top", "Harbor Story", 1},
		{"real_path", origin + "/books/42", "Translated title", 1},
		{"real_query", origin + "/search?searchKey=Harbor&page=2", "Translated title", 1},
		{"real_host", "https://other-opt08.fixture.invalid/books/42", "Translated title", 1},
		{"exact_same", target, "Welcome", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			ft := mockFetcher{fn: func(_ context.Context, addr string, _ http.Header) (*fetcher.Response, error) {
				hits.Add(1)
				if addr != target+"#results" {
					return nil, fmt.Errorf("unexpected fixture target: %q", addr)
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: tc.final, Body: []byte("<h1>" + tc.title + "</h1>")}, nil
			}}
			ts, db := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			rules := fmt.Sprintf("{\"search\":{\"searchUrl\":%q,\"bookList\":\"article.book\",\"name\":\"a@text\",\"bookUrl\":\"a@href\"},\"bookInfo\":{\"name\":\"h1@text\"}}", origin+"/search#results")
			src := seedSource(t, db, uid, origin, rules)
			code, data := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			err := json.Unmarshal(data, &got)
			if err != nil || code != 200 || hits.Load() != 1 || len(got.Failures) != 0 || len(got.Groups) != 1 || got.Groups[0].SourceId != src {
				t.Fatalf("search fixture %d fetch=%d err=%v %s", code, hits.Load(), err, data)
			}
			if got.Total != tc.want || len(got.Groups[0].Items) != tc.want {
				t.Fatalf("OPT08_DNS_CASE_REDIRECT: total=%d expected=%d %s", got.Total, tc.want, data)
			}
			if tc.want == 1 && (got.Groups[0].Items[0].BookUrl != tc.final || got.Groups[0].Items[0].Name != tc.title) {
				t.Fatalf("destination/output changed %s", data)
			}
		})
	}
}
