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

func TestResumeTXTEnglishHeadingStaysWithinLine(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local TXT must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, sample := range []struct{ name, body string }{{"normal", "ordinary beginning."}, {"prose-lines", "Paragraph label follows:\nChapter\n12 readers gathered."}} {
		t.Run(sample.name, func(t *testing.T) {
			body := "Chapter 1 Dawn\n" + sample.body + "\nChapter 2 Evening\nThe end."
			status, raw := importBook(t, base, token, sample.name+".txt", nil, nil, []byte(body))
			if status != http.StatusCreated {
				t.Fatalf("TXT file import status %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			if book.ChapterCount != 2 {
				t.Fatalf("English prose line counted as heading: got %d chapters", book.ChapterCount)
			}
			var count int
			if err := pool.QueryRow(t.Context(), "SELECT total_chapters FROM books WHERE user_id=$1 AND id=$2", uid, book.Book.ID).Scan(&count); err != nil || count != 2 {
				t.Fatalf("independent count=%d, err=%v", count, err)
			}
			path := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var toc api.ChapterList
			if status != http.StatusOK {
				t.Fatalf("TOC status %d", status)
			}
			if err := json.Unmarshal(raw, &toc); err != nil {
				t.Fatal(err)
			}
			if len(toc.Items) != 2 || toc.Items[0].Title != "Chapter 1 Dawn" || toc.Items[1].Title != "Chapter 2 Evening" {
				t.Fatalf("TOC mismatch: %s", raw)
			}
			status, raw = doJSON(t, http.MethodGet, path+"/content?chapter_index=0", token, nil)
			var chapter api.ChapterContent
			if status != http.StatusOK {
				t.Fatalf("content status %d", status)
			}
			if err := json.Unmarshal(raw, &chapter); err != nil {
				t.Fatal(err)
			}
			if sample.name == "prose-lines" && (!strings.Contains(chapter.Content, "12 readers gathered.") || !strings.Contains(chapter.Content, "Paragraph label follows:")) {
				t.Fatalf("prose lost from first chapter: %s", chapter.Content)
			}
		})
	}
}
