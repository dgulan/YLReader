//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT07TXTLiangHeadings(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local book must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, first, second string }{
		{"traditional_chapters", "第一章 山景", "第兩百章 湖畔"},
		{"simplified_sections", "第一节 山景", "第两百节 湖畔"},
		{"unchanged_standard_digits", "第一節 山景", "第二百節 湖畔"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bodies := []string{"山上有兩百棵樹。", "湖畔有两百只鸟。"}
			src := strings.Join([]string{tc.first, bodies[0], tc.second, bodies[1]}, "\n")
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(src))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			endpoint := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, endpoint+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC %d, %v: %s", status, err, raw)
			}
			titles := make([]string, 0, len(toc.Items))
			for _, ch := range toc.Items {
				titles = append(titles, ch.Title)
			}
			if book.ChapterCount != 2 || !slices.Equal(titles, []string{tc.first, tc.second}) {
				t.Fatalf("TXT heading boundary lost: count=%d titles=%q", book.ChapterCount, titles)
			}
			for i, want := range bodies {
				status, raw = doJSON(t, http.MethodGet, fmt.Sprintf("%s/content?chapter_index=%d", endpoint, i), token, nil)
				var content api.ChapterContent
				if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK || content.Content != want {
					t.Fatalf("chapter %d status=%d content=%q err=%v", i, status, content.Content, err)
				}
			}
		})
	}
}
