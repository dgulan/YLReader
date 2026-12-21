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

func TestOPT07TXTEpisodeHeading(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local book must not fetch")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, first, second string }{
		{"japanese_fullwidth", "第１話　出会い", "第２話"},
		{"simplified_colon", "第一话：山景", "第二话 湖畔"},
		{"unchanged_section_control", "第一節 雨夜", "第二節 湖畔"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bodies := []string{"第一段正文。\n第九話の続きが気になる。", "第二段正文里提到了第十话。"}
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
				t.Fatalf("episode chapter count=%d titles=%q", book.ChapterCount, titles)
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
