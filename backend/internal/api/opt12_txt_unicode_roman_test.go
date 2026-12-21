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

func TestOPT12TXTUnicodeRomanChapterOrdinals(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local TXT must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, pw := seedUser(t, pool)
	token := login(t, base, name, pw)
	for _, tc := range []struct{ name, h1, h2 string }{
		{"roman_number_forms_upper", "Chapter Ⅲ Dawn", "Chapter Ⅳ Evening"},
		{"roman_number_forms_lower", "Chap. ⅺ Dawn", "Chap. ⅻ Evening"},
		{"lowercase", "chapter 1 Dawn", "chapter 2 Evening"},
		{"mixed_abbreviation", "chAP. I Dawn", "cHap. II Evening"},
		{"legacy_spelling", "Chapter 1 Dawn", "CHAPTER 2 Evening"},
		{"ordinary_roman", "Chap. I Dawn", "Chap. II Evening"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.h1 + "\nKeep this line.\nchapter\n12 readers gathered.\nchapter vivid prose belongs here.\nChapter Ⅲexample remains in the body.\n" + tc.h2 + "\nOnly second chapter."
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(body))
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			receipt := decodeImport(t, raw)
			bookURL := base + "/books/" + receipt.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, bookURL+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("toc %d: %s (%v)", status, raw, err)
			}
			titles := []string{}
			for _, item := range toc.Items {
				titles = append(titles, item.Title)
			}
			if !slices.Equal(titles, []string{tc.h1, tc.h2}) {
				t.Fatalf("OPT12_TXT_UNICODE_ROMAN: lost directory boundaries; got %q", titles)
			}
			status, raw = doJSON(t, http.MethodGet, bookURL+"/content?chapter_index=0", token, nil)
			var ch api.ChapterContent
			if err := json.Unmarshal(raw, &ch); err != nil || status != http.StatusOK {
				t.Fatalf("content %d: %s (%v)", status, raw, err)
			}
			if !strings.Contains(ch.Content, "chapter\n12 readers gathered.\nchapter vivid prose belongs here.\nChapter Ⅲexample remains in the body.") ||
				strings.Contains(ch.Content, "Only second chapter.") {
				t.Fatalf("body boundary: %q", ch.Content)
			}
		})
	}
}
