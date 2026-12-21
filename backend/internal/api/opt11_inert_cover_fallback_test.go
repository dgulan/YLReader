//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/sandbox"
)

func TestOPT11BookCoverIgnoresInertTemplateCandidates(t *testing.T) {
	const origin = "https://opt11-cover-template.fixture.invalid"
	const detail = origin + "/search?searchKey=Harbor&page=1"
	for _, c := range []struct{ name, page, want string }{
		{"inert_metadata_before_visible", `<head><template><meta property="og:image" content="/false.jpg"></template><meta property="og:image" content="/true.jpg"></head>`, "/true.jpg"},
		{"nested_inert_images_before_visible", `<template><template><img class="book-cover" src="/false.jpg"></template></template><img class="book-cover" src="/true.jpg">`, "/true.jpg"},
		{"inert_image_without_fallback", `<template><img class="cover" src="/false.jpg"></template>`, ""},
		{"visible_metadata_precedes_visible_image_control", `<head><meta property="og:image" content="/true.jpg"></head><img class="cover" src="/other.jpg">`, "/true.jpg"},
		{"visible_lazy_image_control", `<img class="book-cover" data-src="/true.jpg" src="/nocover.jpg">`, "/true.jpg"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{detail: c.page + "<h1>Harbor</h1>"})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.Books.WithFetcher(mock, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, `{"search":{"searchUrl":"/search","bookList":"article","name":"a@text","bookUrl":"a@href"},"bookInfo":{"name":"h1@text"}}`)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var got api.SearchResponse
			if err := json.Unmarshal(raw, &got); err != nil || status != http.StatusOK || got.Total != 1 || len(got.Groups) != 1 || len(got.Groups[0].Items) != 1 || len(got.Failures) != 0 {
				t.Fatalf("search %d %v %s", status, err, raw)
			}
			item := got.Groups[0].Items[0]
			if item.Name != "Harbor" || item.SourceId != src || item.BookUrl != detail {
				t.Fatalf("book identity %s", raw)
			}
			status, raw = doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{"source_id": src, "name": item.Name, "book_url": detail}))
			var added api.Book
			if err := json.Unmarshal(raw, &added); err != nil || status != http.StatusCreated || mock.Count() != 2 {
				t.Fatalf("shelf add %d %v %s requests=%d", status, err, raw, mock.Count())
			}
			cover := func(v *string) string {
				if v == nil {
					return ""
				}
				return *v
			}
			want := c.want
			if want != "" {
				want = origin + want
			}
			if cover(item.CoverUrl) != want || cover(added.CoverUrl) != want {
				t.Fatalf("OPT11_INERT_COVER: search=%q shelf=%q want %q", cover(item.CoverUrl), cover(added.CoverUrl), want)
			}
		})
	}
}
