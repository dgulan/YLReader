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

func TestOPT03TXTTraditionalSections(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local book must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct{ name, one, two string }{
		{"traditional", "第一節 雨夜", "第二節 山路"},
		{"mixed", "第一節 雨夜", "第二节 山路"},
		{"simplified", "第一节 雨夜", "第二节 山路"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Join([]string{tc.one, "這是雨夜的正文。", tc.two, "這是山路的正文。"}, "\n")
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(text))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			endpoint := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, endpoint+"/chapters", token, nil)
			var list api.ChapterList
			if err := json.Unmarshal(raw, &list); err != nil || status != http.StatusOK {
				t.Fatalf("chapters %d %v: %s", status, err, raw)
			}
			titles := make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				titles = append(titles, item.Title)
			}
			if !slices.Equal(titles, []string{tc.one, tc.two}) || book.ChapterCount != 2 {
				t.Fatalf("TXT section boundary lost: titles=%q chapters=%d", titles, book.ChapterCount)
			}
			for i, want := range []string{"這是雨夜的正文。", "這是山路的正文。"} {
				status, raw = doJSON(t, http.MethodGet, fmt.Sprintf("%s/content?chapter_index=%d", endpoint, i), token, nil)
				var content api.ChapterContent
				if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK || content.Content != want {
					t.Fatalf("chapter %d status=%d content=%q err=%v", i, status, content.Content, err)
				}
			}
		})
	}
}
