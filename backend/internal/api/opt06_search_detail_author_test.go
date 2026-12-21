//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOpt06SearchDetailByAuthor(t *testing.T) {
	const origin = "https://detail-by-author.fixture.invalid"
	for _, tc := range []struct {
		name, title, author string
		want                int
	}{
		{"author_only", "Ocean Road", "ALEX HARBOR", 1},
		{"title_only", "Harbor Road", "Other Writer", 1},
		{"neither_matches", "Ocean Road", "Other Writer", 0},
		{"no_title", "", "Harbor", 0},
		{"no_author", "Ocean Road", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const target = origin + "/search?searchKey=Harbor&page=1"
			mock := newTOCMock(map[string]string{target: "<h1>" + tc.title + "</h1><span class='writer'>" + tc.author + "</span>"})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, `{"search":{"searchUrl":"/search","bookList":"article.book","name":"a@text","bookUrl":"a@href"},"bookInfo":{"name":"h1@text","author":".writer@text"}}`)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var out api.SearchResponse
			if err := json.Unmarshal(raw, &out); err != nil || status != http.StatusOK || len(out.Failures) != 0 || len(out.Groups) != 1 || out.Groups[0].SourceId != src || mock.Count() != 1 {
				t.Fatalf("search fixture status=%d calls=%d err=%v: %s", status, mock.Count(), err, raw)
			}
			if out.Total != tc.want || len(out.Groups[0].Items) != tc.want {
				t.Fatalf("AUTHOR_DETAIL_MATCH: got %d want %d: %s", out.Total, tc.want, raw)
			}
			if tc.want == 1 {
				b := out.Groups[0].Items[0]
				if b.Name != tc.title || opt06Text(b.Author) != tc.author || b.BookUrl != target {
					t.Fatalf("detail row mismatch: %s", raw)
				}
			}
		})
	}
}
