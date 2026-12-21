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

func TestOPT10SearchCanonicallyEquivalentTitles(t *testing.T) {
	for _, tc := range []struct {
		name, keyword, content string
		want                   []string
	}{
		{"canonical_exact_beats_prefix", "Café", "<article><a href='/near'>Café Chronicle</a></article><article><a href='/exact'>Cafe\u0301</a></article>", []string{"Cafe\u0301", "Café Chronicle"}},
		{"canonical_detail_found", "Cafe\u0301", `<h1>CAFÉ</h1>`, []string{"CAFÉ"}},
		{"accent_difference_control", "Cafe", `<h1>CAFÉ</h1>`, nil},
		{"compatibility_character_control", "IV", `<h1>Ⅳ</h1>`, nil},
		{"ascii_exact_precedes_prefix", "HARBOR", `<article><a href="/near">Harbor Chronicle</a></article><article><a href="/exact">harbor</a></article>`, []string{"harbor", "Harbor Chronicle"}},
		{"distinct_title_not_a_match", "Αθηνας", `<h1>Αθήνας</h1>`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt10-canonical-title.fixture.invalid"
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
				t.Fatalf("OPT10_CANONICAL_TITLE: got %q want %q", got, tc.want)
			}
		})
	}
}
