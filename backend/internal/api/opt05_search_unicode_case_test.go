//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT05SearchUnicodeCase(t *testing.T) {
	for _, tc := range []struct {
		name, keyword, content string
		want                   []string
	}{
		{"greek_exact_precedes_prefix", "Αθηνας", `<article><a href="/near">Αθηνας Chronicle</a></article><article><a href="/exact">ΑΘΗΝΑΣ</a></article>`, []string{"ΑΘΗΝΑΣ", "Αθηνας Chronicle"}},
		{"greek_detail_fallback", "Αθηνας", `<h1>ΑΘΗΝΑΣ</h1>`, []string{"ΑΘΗΝΑΣ"}},
		{"ascii_exact_precedes_prefix", "HARBOR", `<article><a href="/near">Harbor Chronicle</a></article><article><a href="/exact">harbor</a></article>`, []string{"harbor", "Harbor Chronicle"}},
		{"distinct_title_not_a_match", "Αθηνας", `<h1>Αθήνας</h1>`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt05-title.fixture.invalid"
			keyword := url.QueryEscape(tc.keyword)
			mock := newTOCMock(map[string]string{origin + "/search?searchKey=" + keyword + "&page=1": tc.content})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			const rules = `{"search":{"searchUrl":"/search","bookList":"article","name":"a@text","bookUrl":"a@href"},"bookInfo":{"name":"h1@text"}}`
			src := seedSource(t, pool, uid, origin, rules)
			st, raw := doJSON(t, http.MethodGet, base+"/search?keyword="+keyword, token, nil)
			var r api.SearchResponse
			if err := json.Unmarshal(raw, &r); err != nil || st != 200 || mock.Count() != 1 || len(r.Failures) != 0 || len(r.Groups) != 1 || r.Groups[0].SourceId != src {
				t.Fatalf("search fixture: status=%d err=%v requests=%d body=%s", st, err, mock.Count(), raw)
			}
			var got []string
			for _, item := range r.Groups[0].Items {
				got = append(got, item.Name)
			}
			if !slices.Equal(got, tc.want) || r.Total != len(tc.want) {
				t.Fatalf("SEARCH_UNICODE_CASE: got %q want %q", got, tc.want)
			}
		})
	}
}
