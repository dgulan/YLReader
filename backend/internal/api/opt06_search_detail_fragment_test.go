//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT06SearchSameDocumentNotRedirect(t *testing.T) {
	const origin = "https://opt06-search-fragment.fixture.invalid"
	const doc = origin + "/search?searchKey=Harbor&page=1"
	for _, c := range []struct {
		name, fragment, final, title string
		want                         int
	}{
		{"fragment_stripped", "#results", doc, "Welcome", 0},
		{"fragment_changed", "#results", doc + "#top", "Welcome", 0},
		{"same_document_no_fragment", "", doc, "Welcome", 0},
		{"same_document_matching_title", "#results", doc + "#top", "Harbor Story", 1},
		{"real_detail_redirect", "#results", origin + "/book/42#details", "Different local title", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			ft := mockFetcher{fn: func(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
				calls.Add(1)
				if target != doc+c.fragment {
					return nil, fmt.Errorf("unexpected fixture address %q", target)
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: c.final, Body: []byte("<h1>" + c.title + "</h1>")}, nil
			}}
			ts, pool := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			rules := fmt.Sprintf("{\"search\":{\"searchUrl\":%q,\"bookList\":\"article.book\",\"name\":\"a@text\",\"bookUrl\":\"a@href\"},\"bookInfo\":{\"name\":\"h1@text\"}}", origin+"/search"+c.fragment)
			src := seedSource(t, pool, uid, origin, rules)
			code, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			if err := json.Unmarshal(raw, &got); err != nil || code != http.StatusOK || calls.Load() != 1 || len(got.Failures) != 0 || len(got.Groups) != 1 || got.Groups[0].SourceId != src {
				t.Fatalf("search fixture %d, calls=%d, json=%v: %s", code, calls.Load(), err, raw)
			}
			if got.Total != c.want || len(got.Groups[0].Items) != c.want {
				t.Fatalf("SEARCH_DOC_REDIRECT got=%d want=%d: %s", got.Total, c.want, raw)
			}
			if c.want == 1 && (got.Groups[0].Items[0].Name != c.title || got.Groups[0].Items[0].BookUrl != c.final) {
				t.Fatalf("matched detail output changed: %s", raw)
			}
		})
	}
}
