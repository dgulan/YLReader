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

func TestOPT03TXTRomanHeadingTokenBoundary(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local import unexpectedly requested a network fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	const text = "Chapter I: Dawn\nA morning note.\nChapter Invitation\nThis label belongs to the prose.\nChapter invitation for winter\nChapter II — Dusk\nEvening prose."
	code, raw := importBook(t, base, token, "roman-label.txt", nil, nil, []byte(text))
	if code != http.StatusCreated {
		t.Fatalf("import status %d: %s", code, raw)
	}
	book := decodeImport(t, raw)
	path := base + "/books/" + book.Book.ID.String()
	code, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
	var toc api.ChapterList
	if err := json.Unmarshal(raw, &toc); code != http.StatusOK || err != nil {
		t.Fatalf("TOC status %d, err %v: %s", code, err, raw)
	}
	if len(toc.Items) != 2 || toc.Items[0].Title != "Chapter I: Dawn" || toc.Items[1].Title != "Chapter II — Dusk" {
		t.Fatalf("prose looks like a Roman heading: %s", raw)
	}
	if book.ChapterCount != 2 {
		t.Fatalf("import count = %d, want 2", book.ChapterCount)
	}
	code, raw = doJSON(t, http.MethodGet, path+"/content?chapter_index=0", token, nil)
	var chapter api.ChapterContent
	if err := json.Unmarshal(raw, &chapter); code != http.StatusOK || err != nil {
		t.Fatalf("chapter status %d, err %v: %s", code, err, raw)
	}
	for _, piece := range []string{"Chapter Invitation", "This label belongs to the prose.", "Chapter invitation for winter"} {
		if !strings.Contains(chapter.Content, piece) {
			t.Errorf("chapter content lost %q", piece)
		}
	}
	var stored int
	if err := pool.QueryRow(t.Context(), "SELECT total_chapters FROM books WHERE user_id=$1 AND id=$2", uid, book.Book.ID).Scan(&stored); err != nil || stored != 2 {
		t.Fatalf("persisted readable count %d, err %v", stored, err)
	}
}
