//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestContinuousTXTChapterLineEndings(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local TXT must not fetch a source")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	user, username, password := seedUser(t, pool)
	token := login(t, base, username, password)
	for _, v := range []struct{ name, ending string }{{"lf", "\n"}, {"crlf", "\r\n"}, {"cr", "\r"}} {
		t.Run(v.name, func(t *testing.T) {
			text := strings.Join([]string{"第一章 晨", "晨间正文。", "", "第二章 夜", "夜间正文。"}, v.ending)
			status, raw := importBook(t, base, token, "reading-"+v.name+".txt", nil, nil, []byte(text))
			if status != http.StatusCreated {
				t.Fatalf("import status %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			if book.ChapterCount != 2 {
				t.Fatalf("imported chapter count = %d, want 2; warnings=%v", book.ChapterCount, book.Warnings)
			}
			var saved int
			if err := pool.QueryRow(t.Context(), "SELECT total_chapters FROM books WHERE id=$1 AND user_id=$2", book.Book.ID, user).Scan(&saved); err != nil {
				t.Fatal(err)
			}
			if saved != 2 {
				t.Fatalf("separate SQL read after import commit: chapter count = %d", saved)
			}
			t.Logf("separate SQL read after import commit: chapter count = %d", saved)
			path := base + "/books/" + book.Book.ID.String()
			status, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			if status != http.StatusOK {
				t.Fatalf("TOC status %d: %s", status, raw)
			}
			var toc api.ChapterList
			if err := json.Unmarshal(raw, &toc); err != nil {
				t.Fatal(err)
			}
			if toc.Total != 2 || len(toc.Items) != 2 {
				t.Fatalf("TOC chapter count differs: %s", raw)
			}
			for i, want := range []struct{ title, text, other string }{{"第一章 晨", "晨间正文。", "夜间正文。"}, {"第二章 夜", "夜间正文。", "晨间正文。"}} {
				got := toc.Items[i]
				if got.Title != want.title || got.IsVolume || got.ChapterIndex == nil || *got.ChapterIndex != i {
					t.Fatalf("TOC entry %d: %+v", i, got)
				}
				status, raw = doJSON(t, http.MethodGet, fmt.Sprintf("%s/content?chapter_index=%d", path, i), token, nil)
				if status != http.StatusOK {
					t.Fatalf("content status %d: %s", status, raw)
				}
				var body struct {
					Content string `json:"content"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(body.Content, want.text) || strings.Contains(body.Content, want.other) {
					t.Fatalf("chapter %d body = %q", i, body.Content)
				}
			}
			if len(book.Warnings) != 0 {
				t.Errorf("unexpected warnings: %v", book.Warnings)
			}
		})
	}
}
