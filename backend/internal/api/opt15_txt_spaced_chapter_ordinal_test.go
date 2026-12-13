//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestOPT15TXTSpacedChapterOrdinal(t *testing.T) {
	for _, c := range []struct {
		name  string
		heads []string
	}{
		{"spaced_arabic", []string{"第 1 章 初見", "第 2 章 歸來"}},
		{"spaced_chinese", []string{"第　十　節 初見", "第　十一　節 歸來"}},
		{"spaced_episode", []string{"第\t１２　話：初見", "第\t１３　話：歸來"}},
		{"unspaced_control", []string{"第一章 初見", "第二章 歸來"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			bodies := []string{"燈亮了。\n第\n３\n章不跨行。\n第 4 回合仍是正文。", "門開了。\n眾人相視。"}
			input := strings.Join([]string{c.heads[0], bodies[0], c.heads[1], bodies[1]}, "\n")
			st, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(input))
			if st != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", st, raw)
			}
			b := decodeImport(t, raw)
			st, toc := getChapters(t, base, token, b.Book.ID.String(), "")
			if st != http.StatusOK {
				t.Fatalf("TOC HTTP=%d", st)
			}
			var titles []string
			for _, row := range toc.Items {
				titles = append(titles, row.Title)
			}
			if b.ChapterCount != 2 || !slices.Equal(titles, c.heads) {
				t.Fatalf("OPT15_SPACED_ORDINAL: titles=%q count=%d want=%q", titles, b.ChapterCount, c.heads)
			}
			for i, want := range bodies {
				st, got := getContent(t, base, token, b.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if st != http.StatusOK || got.Content != want {
					t.Fatalf("content[%d] HTTP=%d got %q want %q", i, st, got.Content, want)
				}
			}
		})
	}
}
