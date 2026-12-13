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
)

func TestOPT07EPUBTemplateIsNotReadingText(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	data := buildEPUB(t, "Field notes", "Test author", []epubChapter{
		{Title: "Inline", Content: `A <em>clear</em> <template><span>Draft placeholder</span></template>sentence.`},
		{Title: "Block", Content: `First paragraph.</p><template><p>Draft paragraph</p><template>Draft nested text</template></template><p>Second paragraph.`},
		{Title: "Control", Content: `A template is a <em>pattern</em>.`},
	}, nil)
	status, raw := importBook(t, base, token, "opt07-inert-template.epub", nil, nil, data)
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	for i, tc := range []struct{ name, want string }{
		{"inline", "Inline\n\nA clear sentence."},
		{"nested_block", "Block\n\nFirst paragraph.\n\nSecond paragraph."},
		{"literal_control", "Control\n\nA template is a pattern."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doJSON(t, http.MethodGet, fmt.Sprintf("%s/books/%s/content?chapter_index=%d", base, book.Book.ID, i), token, nil)
			var body api.ChapterContent
			if err := json.Unmarshal(raw, &body); err != nil || status != http.StatusOK {
				t.Fatalf("read %d, err=%v: %s", status, err, raw)
			}
			if body.Content != tc.want {
				t.Fatalf("chapter text = %q, want %q", body.Content, tc.want)
			}
		})
	}
}
