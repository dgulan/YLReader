//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestOPT14TXTHorizontalNumericHeadings(t *testing.T) {
	for _, c := range []struct {
		name          string
		heads, bodies []string
	}{
		{"fullwidth_ideographic", []string{"１、上弦月", "２、下弦月"}, []string{"正文。\n４２\n独立数字仍是正文。", "后记。"}},
		{"fullwidth_dot", []string{"１．迎风", "２．听潮"}, []string{"正文。\n４２．\n不能跨行组成标题。", "后记。"}},
		{"mixed_number_forms", []string{"1. 上弦月", "２　下弦月"}, []string{"正文。", "后记。"}},
		{"ascii_control", []string{"1. 开始", "2、结尾"}, []string{"正文。\n42\n独立数字仍是正文。", "后记。"}},
		{"explicit_chapter_priority", []string{"第一章 春", "第二章 秋"}, []string{"１、门内\n２．门外\n３　院中", "后记。"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			input := strings.Join([]string{c.heads[0], c.bodies[0], c.heads[1], c.bodies[1]}, "\r\n")
			status, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(input))
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", status, raw)
			}
			b := decodeImport(t, raw)
			status, toc := getChapters(t, base, token, b.Book.ID.String(), "")
			if status != http.StatusOK {
				t.Fatalf("TOC HTTP=%d", status)
			}
			var titles []string
			for _, row := range toc.Items {
				titles = append(titles, row.Title)
			}
			if b.ChapterCount != 2 || !slices.Equal(titles, c.heads) {
				t.Fatalf("OPT14_NUMERIC_WIDTH: titles=%q count=%d want=%q", titles, b.ChapterCount, c.heads)
			}
			for i, want := range c.bodies {
				status, got := getContent(t, base, token, b.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if status != http.StatusOK || got.Content != want {
					t.Fatalf("content[%d] HTTP=%d got %q want %q", i, status, got.Content, want)
				}
			}
		})
	}
}
