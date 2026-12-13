//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestOPT13TXTEpisodeTitleSeparator(t *testing.T) {
	for _, c := range []struct {
		name   string
		titles []string
	}{
		{"fullwidth_episode_middle_dot", []string{"第１話・出会い", "第２話・雨の夜"}},
		{"simplified_episode_dash", []string{"第一话—初见", "第二话—回望"}},
		{"edition_colon_control", []string{"第一话：初见", "第二话：回望"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			_, user, p := seedUser(t, db)
			tok := login(t, base, user, p)
			bodies := []string{"风起。\n第九話の続きが気になる。", "夜深。\n第十话。\n并不是标题。"}
			rawText := strings.Join([]string{c.titles[0], bodies[0], c.titles[1], bodies[1]}, "\n")
			st, raw := importBook(t, base, tok, c.name+".txt", nil, nil, []byte(rawText))
			if st != http.StatusCreated {
				t.Fatalf("import %d: %s", st, raw)
			}
			b := decodeImport(t, raw)
			st, toc := getChapters(t, base, tok, b.Book.ID.String(), "")
			if st != http.StatusOK {
				t.Fatalf("TOC %d", st)
			}
			var titles []string
			for _, ch := range toc.Items {
				titles = append(titles, ch.Title)
			}
			if b.ChapterCount != 2 || !slices.Equal(titles, c.titles) {
				t.Fatalf("OPT13_EPISODE_TITLE_SEPARATOR: names=%q count=%d want=%q", titles, b.ChapterCount, c.titles)
			}
			for i, want := range bodies {
				st, text := getContent(t, base, tok, b.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
				if st != http.StatusOK || text.Content != want {
					t.Fatalf("chapter %d=%q HTTP=%d want=%q", i, text.Content, st, want)
				}
			}
		})
	}
}
