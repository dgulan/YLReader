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

func TestOPT05TXTUnicodeBoundaries(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local TXT must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, pw := seedUser(t, pool)
	token := login(t, base, name, pw)
	for _, c := range []struct{ name, headingBreak, proseBreak, wantBreak string }{
		{"unicode-lines", "\u2028", "\u2028", "\n"},
		{"unicode-paragraphs", "\u2029", "\u2029", "\n\n"},
		{"mixed", "\r\n", "\u2029", "\n\n"},
		{"lf", "\n", "\n", "\n"},
		{"crlf", "\r\n", "\r\n", "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			const h1, h2 = "第一章 晨光", "第二章 晚风"
			data := strings.Join([]string{h1, "第一段正文。" + c.proseBreak + "第二段正文。", h2, "下一章内容。"}, c.headingBreak)
			code, raw := importBook(t, base, token, c.name+".txt", nil, nil, []byte(data))
			if code != http.StatusCreated {
				t.Fatalf("upload %d: %s", code, raw)
			}
			book := decodeImport(t, raw)
			path := base + "/books/" + book.Book.ID.String()
			code, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || code != http.StatusOK {
				t.Fatalf("directory %d: %s (%v)", code, raw, err)
			}
			var titles []string
			for _, v := range toc.Items {
				titles = append(titles, v.Title)
			}
			if !slices.Equal(titles, []string{h1, h2}) || book.ChapterCount != 2 {
				t.Fatalf("unicode chapter boundaries lost: %q, count=%d", titles, book.ChapterCount)
			}
			code, raw = doJSON(t, http.MethodGet, path+"/content?chapter_index=0", token, nil)
			var ch api.ChapterContent
			if err := json.Unmarshal(raw, &ch); err != nil || code != http.StatusOK {
				t.Fatalf("content %d: %s (%v)", code, raw, err)
			}
			if !strings.Contains(ch.Content, "第一段正文。"+c.wantBreak+"第二段正文。") || strings.Contains(ch.Content, "下一章内容。") {
				t.Errorf("unicode paragraph boundaries lost: %q", ch.Content)
			}
		})
	}
}
