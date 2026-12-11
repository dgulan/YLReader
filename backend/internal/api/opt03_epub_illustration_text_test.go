//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT03EPUBIllustrationText(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local EPUB image must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	const content = `Before <img src="route.png" alt="东岸 &amp; 西岸"/> after.<br/><img src="decoration.png" alt=""/>Ordinary <em>inline</em> text.<img src="missing.png"/>`
	data := buildEPUB(t, "图示说明", "Test author", []epubChapter{{Title: "路线", Content: content}}, nil)
	status, raw := importBook(t, base, token, "illustration-text.epub", nil, nil, data)
	if status != http.StatusCreated {
		t.Fatalf("import status %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
	var body api.ChapterContent
	if err := json.Unmarshal(raw, &body); err != nil || status != http.StatusOK {
		t.Fatalf("body status %d, err %v: %s", status, err, raw)
	}
	if !strings.HasSuffix(body.Content, "\nOrdinary inline text.") {
		t.Fatalf("decorative images or inline prose changed: %q", body.Content)
	}
	if !strings.Contains(body.Content, "Before 东岸 & 西岸 after.") {
		t.Fatalf("illustration description was lost: %q", body.Content)
	}
}
