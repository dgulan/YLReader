//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT10TXTFormFeedIsPageBoundary(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	for _, tc := range []struct{ name, input, first, second string }{
		{"page_before_chapter", "第一章 晨光\n甲段。\f第二章 雨声\n乙段。", "甲段。", "乙段。"},
		{"page_between_paragraphs", "第一章 晨光\n甲段。\f续段。\n第二章 雨声\n乙段。", "甲段。\n\n续段。", "乙段。"},
		{"blank_line_control", "第一章 晨光\n甲段。\n\n续段。\n第二章 雨声\n乙段。", "甲段。\n\n续段。", "乙段。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(tc.input))
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d %s", status, raw)
			}
			book := decodeImport(t, raw)
			url := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, url+"/chapters", token, nil)
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil || status != http.StatusOK {
				t.Fatalf("TOC HTTP=%d %s %v", status, raw, err)
			}
			if len(toc.Items) != 2 || book.ChapterCount != 2 {
				t.Fatalf("OPT10_TXT_PAGE_BOUNDARY: expected 2 unmodified headings, got %s", raw)
			}
			for i, want := range []string{"第一章 晨光", "第二章 雨声"} {
				if item := toc.Items[i]; item.IsVolume || item.ChapterIndex == nil || *item.ChapterIndex != i || item.Title != want {
					t.Fatalf("heading or order changed: %s", raw)
				}
			}
			for _, expect := range []struct{ query, want string }{{"?chapter_index=0", tc.first}, {"?chapter_index=1", tc.second}} {
				code, body := getContent(t, base, token, book.Book.ID.String(), expect.query)
				if code != http.StatusOK {
					t.Fatalf("content HTTP %d", code)
				}
				if body.Content != expect.want {
					t.Fatalf("OPT10_TXT_PAGE_BOUNDARY: got %q want %q", body.Content, expect.want)
				}
			}
		})
	}
}
