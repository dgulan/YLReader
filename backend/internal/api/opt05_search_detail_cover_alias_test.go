//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT05SearchDetailCoverAlias(t *testing.T) {
	const origin = "https://opt05-cover.fixture.invalid"
	const target = origin + "/search?searchKey=Harbor&page=1"
	for _, tc := range []struct{ name, detail, want string }{
		{"structured_accepted_alias", "\"bookInfo\":{\"name\":\"h1@text\",\"coverURL\":\"#custom@data-cover\"}", origin + "/custom.jpg"},
		{"legacy_accepted_alias", "\"ruleBookInfo\":{\"name\":\"h1@text\",\"coverURL\":\"#custom@data-cover\"}", origin + "/custom.jpg"},
		{"existing_rule_priority", "\"bookInfo\":{\"name\":\"h1@text\",\"coverUrl\":\"#preferred@data-cover\",\"coverURL\":\"#custom@data-cover\"}", origin + "/preferred.jpg"},
		{"metadata_fallback_without_rule", "\"bookInfo\":{\"name\":\"h1@text\"}", origin + "/generic.jpg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const body = "<meta property='og:image' content='/generic.jpg'><h1>Harbor Story</h1><div id='custom' data-cover='/custom.jpg'></div><div id='preferred' data-cover='/preferred.jpg'></div>"
			mock := newTOCMock(map[string]string{target: body})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, pool)
			token := login(t, base, name, pass)
			rules := fmt.Sprintf("{\"search\":{\"searchUrl\":%q,\"bookList\":\"article.card\",\"name\":\"a@text\",\"bookUrl\":\"a@href\"},%s}", origin+"/search", tc.detail)
			src := seedSource(t, pool, uid, origin, rules)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusOK || got.Total != 1 || len(got.Groups) != 1 || len(got.Groups[0].Items) != 1 || len(got.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search control failed: HTTP=%d parse=%v requests=%d body=%s", status, err, mock.Count(), raw)
			}
			item := got.Groups[0].Items[0]
			if item.Name != "Harbor Story" || item.SourceId != src || item.BookUrl != target {
				t.Fatalf("wrong selected result: %s", raw)
			}
			if item.CoverUrl == nil || *item.CoverUrl != tc.want {
				t.Fatalf("SEARCH_DETAIL_COVER_ALIAS: want %s; got %s", tc.want, raw)
			}
		})
	}
}
