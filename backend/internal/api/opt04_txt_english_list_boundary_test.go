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

func TestOPT04TXTEnglishBeforeListFallback(t *testing.T) {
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
		{"english_with_numbered_prose", "Chapter 1: Packing\n1. Lamp\n2. Book\nChapter 2: Leaving\n3. Water\n4. Pencil", []string{"Chapter 1: Packing", "Chapter 2: Leaving"}, []string{"1. Lamp", "2. Book"}},
		{"english_without_numbered_prose", "Chapter 1: Packing\nPut the lamp away.\nChapter 2: Leaving\nClose the door.", []string{"Chapter 1: Packing", "Chapter 2: Leaving"}, []string{"Put the lamp away."}},
		{"numeric_only", "1. Packing\nFirst the lamp is safely put away.\n2. Leaving\nFinally we can close the door.", []string{"1. Packing", "2. Leaving"}, []string{"First the lamp is safely put away."}},
		{"one_heading_keeps_fallback", "Chapter 1: Instructions\n1. Packing\nFirst the lamp is safely put away.\n2. Leaving\nFinally we can close the door.", []string{"序章", "1. Packing", "2. Leaving"}, []string{"Chapter 1: Instructions"}},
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
			if strings.Contains(content.Content, "3. Water") {
				t.Fatalf("read next section's line: %q", content.Content)
			}
		})
	}
}
