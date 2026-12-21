//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT07EPUBFigureCaptionBoundaries(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch images")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	data := buildEPUB(t, "Field notebook", "Test author", []epubChapter{
		{Title: "Map", Content: `Before ordinary <em>prose</em>.</p><figure><img src="map.png" alt="River map"/><figcaption>Map of the <em>north</em> bank.</figcaption></figure><p>After ordinary <strong>prose</strong>.`},
		{Title: "Captions around illustrations", Content: `Start.</p><figure><figcaption>Cap <b>one</b></figcaption><img src="a.png" alt="Map one"/></figure><figure><img src="b.png" alt=""/><figcaption>Cap two</figcaption></figure><p>End.`},
		{Title: "Inline control", Content: `An <em>ordinary</em> illustration <img src="inline.png" alt="(map)"/> in a sentence.`},
	}, nil)
	status, raw := importBook(t, base, token, "opt07-figure-captions.epub", nil, nil, data)
	if status != http.StatusCreated {
		t.Fatalf("import status %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	for _, tt := range []struct{ name, index, want string }{
		{"image_before_caption", "0", "Map\n\nBefore ordinary prose.\n\nRiver map\n\nMap of the north bank.\n\nAfter ordinary prose."},
		{"caption_first_and_decorative_image", "1", "Captions around illustrations\n\nStart.\n\nCap one\n\nMap one\n\nCap two\n\nEnd."},
		{"unchanged_inline_control", "2", "Inline control\n\nAn ordinary illustration (map) in a sentence."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, raw := doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index="+tt.index, token, nil)
			var body api.ChapterContent
			if err := json.Unmarshal(raw, &body); err != nil || status != http.StatusOK {
				t.Fatalf("body status %d, err %v: %s", status, err, raw)
			}
			if body.Content != tt.want {
				t.Fatalf("chapter text = %q; want %q", body.Content, tt.want)
			}
		})
	}
}
