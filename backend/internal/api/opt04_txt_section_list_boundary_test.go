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

func TestOPT04TXTSectionsBeforeListFallback(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local book must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	for _, tc := range []struct {
		name, text string
		want       []string
		firstItems []string
	}{
		{"explicit_sections", "第一节 清点\n1. 灯\n2. 书\n第二節 出门\n3. 水\n4. 笔", []string{"第一节 清点", "第二節 出门"}, []string{"1. 灯", "2. 书"}},
		{"explicit_chapters", "第一章 清点\n1. 灯\n2. 书\n第二章 出门\n3. 水\n4. 笔", []string{"第一章 清点", "第二章 出门"}, []string{"1. 灯", "2. 书"}},
		{"numeric_only", "1. 清点\n先把灯收好。\n2. 出门\n再把门关好。", []string{"1. 清点", "2. 出门"}, []string{"先把灯收好。"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(tc.text))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			endpoint := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, endpoint+"/chapters", token, nil)
			var list api.ChapterList
			if err := json.Unmarshal(raw, &list); err != nil || status != http.StatusOK {
				t.Fatalf("directory %d %v: %s", status, err, raw)
			}
			titles := make([]string, 0, len(list.Items))
			for _, ch := range list.Items {
				titles = append(titles, ch.Title)
			}
			if !slices.Equal(titles, tc.want) {
				t.Fatalf("numbered prose replaced explicit headings: got %q, want %q", titles, tc.want)
			}
			status, raw = doJSON(t, http.MethodGet, endpoint+"/content?chapter_index=0", token, nil)
			var content api.ChapterContent
			if err := json.Unmarshal(raw, &content); err != nil || status != http.StatusOK {
				t.Fatalf("chapter %d %v: %s", status, err, raw)
			}
			for _, line := range tc.firstItems {
				if !strings.Contains(content.Content, line) {
					t.Fatalf("missing ordinary list line %q: %q", line, content.Content)
				}
			}
			if strings.Contains(content.Content, "3. 水") {
				t.Fatalf("read next section's line: %q", content.Content)
			}
		})
	}
}
