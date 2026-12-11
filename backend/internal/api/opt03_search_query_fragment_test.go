//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"yreader/backend/internal/engine/fetcher"
)

func TestOPT03SearchQueryBeforeFragment(t *testing.T) {
	const keyword = "山 海+"
	const body = `<div class="book"><a class="title" href="/book/1">山 海+</a></div>`
	targets := make(chan *url.URL, 8)
	ts, pool := newTestServer(t, mockFetcher{fn: func(_ context.Context, raw string, _ http.Header) (*fetcher.Response, error) {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		targets <- u
		return &fetcher.Response{StatusCode: http.StatusOK, Body: []byte(body), FinalURL: raw}, nil
	}})
	base := ts.URL + "/api/v1"
	for _, tc := range []struct{ name, path, key, sort string }{
		{"fragment", "/search#head?section=2", "searchKey", ""},
		{"query_and_fragment", "/search?sort=recent#head", "searchKey", "recent"},
		{"ordinary_query", "/search?sort=recent", "searchKey", "recent"},
		{"explicit_template", "/search?term={{key}}&page={{page}}#head", "term", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uid, name, password := seedUser(t, pool)
			token := login(t, base, name, password)
			rules, err := json.Marshal(map[string]any{"search": map[string]string{
				"searchUrl": "http://opt03-search.example" + tc.path, "bookList": "div.book", "name": ".title@text", "bookUrl": ".title@href",
			}})
			if err != nil {
				t.Fatal(err)
			}
			seedSource(t, pool, uid, "http://opt03-search.example/", string(rules))
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword="+url.QueryEscape(keyword)+"&page=3", token, nil)
			var result struct{ Total int }
			if err := json.Unmarshal(raw, &result); err != nil || status != http.StatusOK || result.Total != 1 {
				t.Fatalf("search %d %v: %s", status, err, raw)
			}
			select {
			case u := <-targets:
				if u.Query().Get(tc.key) != keyword || u.Query().Get("page") != "3" || u.Query().Get("sort") != tc.sort {
					t.Fatalf("search query lost into fragment: %q", u)
				}
			default:
				t.Fatal("source fetch was not called")
			}
		})
	}
}
