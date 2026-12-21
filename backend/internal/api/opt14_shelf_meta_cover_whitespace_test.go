//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
)

func TestOPT14ShelfMetadataCoverWhitespace(t *testing.T) {
	const host = "https://cover-metadata.example"
	cases := []struct{ name, tag, want string }{
		{"padded_property", `<meta property="  OG:IMAGE  " content="/main.jpg">`, "/main.jpg"},
		{"padded_name", "<meta name=\"\t twitter:image \t\" content=\"/main.jpg\">", "/main.jpg"},
		{"plain_metadata", `<meta property="og:image" content="/main.jpg">`, "/main.jpg"},
		{"unrelated_metadata", `<meta name="author" content="/main.jpg">`, "/shelf.jpg"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			detail := host + "/book/" + c.name
			mock := mockFetcher{fn: func(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
				if target != detail {
					return nil, fmt.Errorf("unexpected detail target %q", target)
				}
				return &fetcher.Response{StatusCode: http.StatusOK, FinalURL: detail, Body: []byte("<head>" + c.tag + "</head><body><img class='book-cover' src='/shelf.jpg'></body>")}, nil
			}}
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.Books.WithFetcher(mock, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, user, password := seedUser(t, db)
			token := login(t, base, user, password)
			source := seedSource(t, db, uid, host, "{}")
			payload, err := json.Marshal(map[string]any{"name": "海港故事", "source_id": source, "book_url": detail})
			if err != nil {
				t.Fatal(err)
			}
			status, raw := doJSON(t, http.MethodPost, base+"/books", token, payload)
			var added api.Book
			if err := json.Unmarshal(raw, &added); status != http.StatusCreated || err != nil {
				t.Fatalf("add HTTP=%d err=%v body=%s", status, err, raw)
			}
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+added.Id.String(), token, nil)
			var saved api.Book
			if err := json.Unmarshal(raw, &saved); status != http.StatusOK || err != nil {
				t.Fatalf("get HTTP=%d err=%v body=%s", status, err, raw)
			}
			if added.CoverUrl == nil || saved.CoverUrl == nil {
				t.Fatalf("missing cover add=%v read=%v", added.CoverUrl, saved.CoverUrl)
			}
			if want := host + c.want; *added.CoverUrl != want || *saved.CoverUrl != want {
				t.Fatalf("OPT14_META_COVER_PADDING: add=%q read=%q want=%q", *added.CoverUrl, *saved.CoverUrl, want)
			}
		})
	}
}
