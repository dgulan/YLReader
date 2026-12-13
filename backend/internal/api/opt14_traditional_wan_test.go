//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestOPT14TraditionalTenThousandTXT(t *testing.T) {
	for _, c := range []struct {
		name  string
		heads []string
	}{
		{"traditional_chapters", []string{"第一萬零一章 轉折", "第一萬零二章 重逢"}},
		{"traditional_episodes", []string{"第一萬零一話：轉折", "第一萬零二話：重逢"}},
		{"simplified_control", []string{"第一万零一章 转折", "第一万零二章 重逢"}},
		{"traditional_low_control", []string{"第一千零一章 轉折", "第一千零二章 重逢"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			bodies := []string{"燈亮了。\n萬家燈火仍是正文。", "門開了。\n眾人相視。"}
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
				t.Fatalf("OPT14_TRADITIONAL_WAN: titles=%q count=%d want=%q", titles, b.ChapterCount, c.heads)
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
