//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT10SearchCoverKeepsFirstUsableRuleResult(t *testing.T) {
	const origin = "https://opt10-search-cover.fixture.invalid"
	const first = `<span class="cover" data-cover="/img/first.jpg"></span>`
	const second = `<span class="cover" data-cover="/img/second.jpg"></span>`
	const placeholder = `<span class="cover" data-cover="/img/nocover.jpg"></span>`
	for _, tc := range []struct {
		name         string
		detail       bool
		covers, want string
	}{
		{"list_multiple", false, first + second, origin + "/img/first.jpg"},
		{"detail_multiple", true, first + second, origin + "/img/first.jpg"},
		{"detail_skips_placeholder", true, placeholder + second, origin + "/img/second.jpg"},
		{"detail_fallback_control", true, placeholder, origin + "/fallback.jpg"},
		{"list_single_control", false, second, origin + "/img/second.jpg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			header := `<meta property="og:image" content="/fallback.jpg">`
			body := header + `<article><a href="/book/harbor">Harbor</a>` + tc.covers + `</article>`
			if tc.detail {
				body = header + "<h1>Harbor</h1>" + tc.covers
			}
			mock := newTOCMock(map[string]string{origin + "/search?searchKey=Harbor&page=1": body})
			ts, pool := newTestServer(t, mock)
			uid, name, pass := seedUser(t, pool)
			base := ts.URL + "/api/v1"
			token := login(t, base, name, pass)
			src := seedSource(t, pool, uid, origin, `{"search":{"searchUrl":"/search","bookList":"article","name":"a@text","bookUrl":"a@href","coverUrl":".cover@data-cover"},"bookInfo":{"name":"h1@text","coverUrl":".cover@data-cover"}}`)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var sr api.SearchResponse
			if err := json.Unmarshal(raw, &sr); err != nil || status != http.StatusOK || sr.Total != 1 || len(sr.Groups) != 1 || len(sr.Groups[0].Items) != 1 || len(sr.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search %d %v %s", status, err, raw)
			}
			item := sr.Groups[0].Items[0]
			if item.Name != "Harbor" || item.SourceId != src {
				t.Fatalf("wrong book result: %s", raw)
			}
			if item.CoverUrl == nil || *item.CoverUrl != tc.want {
				t.Fatalf("OPT10_SEARCH_RULE_COVER: want %q: %s", tc.want, raw)
			}
		})
	}
}
