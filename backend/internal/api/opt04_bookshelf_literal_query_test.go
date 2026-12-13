//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT04BookshelfLiteralQuery(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	const origin = "https://opt04-shelf.fixture.invalid"
	source := seedSource(t, pool, uid, origin, "{}")
	for i, b := range []struct{ name, author string }{
		{"Read 100% Today", "Harbor"},
		{"Read 1000 Today", "Harbor"},
		{"Other Diary", "Li_Wei"},
		{"Seaside Diary", "LiXWei"},
		{"A\\B Travels", "Writer"},
		{"AB Travels Extra", "Writer"},
	} {
		status, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
			"name": b.name, "author": b.author, "source_id": source, "book_url": fmt.Sprintf("%s/book/%d", origin, i),
		}))
		if status != http.StatusCreated {
			t.Fatalf("fixture book %q: status=%d body=%s", b.name, status, raw)
		}
	}
	for _, tc := range []struct {
		name, q, title string
		total          int
	}{
		{"percent_title", "100%", "Read 100% Today", 1},
		{"underscore_author", "li_wei", "Other Diary", 1},
		{"backslash_title", "A\\B", "A\\B Travels", 1},
		{"ordinary_casefold", " TODAY ", "", 2},
		{"unfiltered", "", "", 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := "/books?page_size=20&q=" + url.QueryEscape(tc.q)
			status, raw := doJSON(t, http.MethodGet, base+query, token, nil)
			var got api.BookPage
			if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusOK {
				t.Fatalf("unexpected bookshelf status=%d parse=%v: %s", status, err, raw)
			}
			if got.Total != tc.total || len(got.Items) != tc.total || tc.title != "" && got.Items[0].Name != tc.title {
				t.Fatalf("BOOKSHELF_LITERAL_QUERY: wanted title=%q total=%d; got %s", tc.title, tc.total, raw)
			}
		})
	}
}
