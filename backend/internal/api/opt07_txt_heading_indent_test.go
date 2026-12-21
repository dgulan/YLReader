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

func TestOPT07TXTHeadingIndent(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local book must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, first, second, indentA, indentB string }{
		{"nonbreaking_chinese", "第一章 山景", "第二章 湖畔", "\u00a0", "\u202f"},
		{"typographic_english", "Chapter 1 Hills", "Chapter 2 Lake", "\u2002", "\u2009"},
		{"legacy_indent", "第一节 山景", "第二节 湖畔", " \t", "\u3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bodies := []string{"山上有兩百棵樹。", "湖畔有两百只鸟；文中提到 Chapter 3 但仍是正文。"}
			src := strings.Join([]string{tc.indentA + tc.first, bodies[0], tc.indentB + tc.second, bodies[1]}, "\n")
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
