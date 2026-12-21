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

func TestOPT05TXTClassicalChapters(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local TXT must not fetch")
	}})
	base := ts.URL + "/api/v1"
	_, name, pw := seedUser(t, pool)
	token := login(t, base, name, pw)
	for _, tc := range []struct{ name, h1, h2 string }{
		{"classical", "第一回 风起", "第二回 云开"},
		{"classical_fullwidth", "第１回：石桥", "第２回"},
		{"ordinary_chapters", "第一章 露珠", "第二章 暮色"},
		{"section_control", "第一節 星光", "第二節 日出"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.h1 + "\n正文提到第一回，但不是新的标题。\n第一回合结束。\n第二回合仍在继续。\n灯火依旧。\n" + tc.h2 + "\n第二段另有正文。"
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
				t.Fatalf("TXT_CLASSICAL: lost directory boundaries; got %q", titles)
			}
			status, raw = doJSON(t, http.MethodGet, bookURL+"/content?chapter_index=0", token, nil)
			var ch api.ChapterContent
			if err := json.Unmarshal(raw, &ch); err != nil || status != http.StatusOK {
				t.Fatalf("content %d: %s (%v)", status, raw, err)
			}
			if !strings.Contains(ch.Content, "正文提到第一回，但不是新的标题。\n第一回合结束。\n第二回合仍在继续。\n灯火依旧。") ||
				strings.Contains(ch.Content, "第二段另有正文。") {
				t.Fatalf("body boundary: %q", ch.Content)
			}
		})
	}
}
