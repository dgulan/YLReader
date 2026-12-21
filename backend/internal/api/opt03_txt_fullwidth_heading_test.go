//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT03TXTFullwidthNumberedChapterHeadings(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local import must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ filename, unit string }{{"fullwidth-chapters.txt", "章"}, {"fullwidth-sections.txt", "节"}} {
		t.Run(tc.unit, func(t *testing.T) {
			first, last := "第１２"+tc.unit+" 雨夜", "第13"+tc.unit+" 清晨"
			text := first + "\n第一段应只在雨夜。\n" + last + "\n第二段应只在清晨。"
			status, raw := importBook(t, base, token, tc.filename, nil, nil, []byte(text))
			if status != http.StatusCreated {
				t.Fatalf("import status %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			path := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC status %d, err %v: %s", status, err, raw)
			}
			titles := make([]string, 0, len(toc.Items))
			for _, item := range toc.Items {
				titles = append(titles, item.Title)
			}
			if !slices.Equal(titles, []string{first, last}) || book.ChapterCount != 2 {
				t.Fatalf("fullwidth heading not recognized: titles %q, chapters %d", titles, book.ChapterCount)
			}
			status, raw = doJSON(t, http.MethodGet, path+"/content?chapter_index=0", token, nil)
			var content api.ChapterContent
			if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK {
				t.Fatalf("content status %d, err %v: %s", status, err, raw)
			}
			if !strings.Contains(content.Content, "第一段应只在雨夜。") || strings.Contains(content.Content, "第二段应只在清晨。") {
				t.Fatalf("wrong chapter body %q", content.Content)
			}
		})
	}
}
