//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestResumeLocalReadableNeighbors(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Error("local chapter called fetcher")
		return nil, fmt.Errorf("unneeded fetch")
	}})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	file := buildEPUB(t, "阅读邻章", "作者", []epubChapter{
		{Title: "第一章", Content: "晨间"}, {Title: "卷中", Volume: true}, {Title: "第二章", Content: "正午"}, {Title: "第三章", Content: "夜晚"},
	}, nil)
	code, body := importBook(t, base, token, "neighbors.epub", nil, nil, file)
	if code != http.StatusCreated {
		t.Fatalf("import=%d %s", code, body)
	}
	b := decodeImport(t, body)
	var readable, volumes int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE c.chapter_index IS NOT NULL), count(*) FILTER (WHERE c.is_volume)
 FROM chapters c JOIN books b ON c.book_id=b.id WHERE b.user_id=$1 AND b.id=$2`, uid, b.Book.ID).Scan(&readable, &volumes); err != nil || readable != 3 || volumes != 1 {
		t.Fatalf("independent readback = %d/%d err=%v", readable, volumes, err)
	}
	for _, tc := range []struct {
		name              string
		index, prev, next int
	}{{"first", 0, -1, 1}, {"middle", 1, 0, 2}, {"last", 2, 1, -1}} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := doJSON(t, http.MethodGet, fmt.Sprintf("%s/books/%s/content?chapter_index=%d", base, b.Book.ID, tc.index), token, nil)
			if code != http.StatusOK {
				t.Fatalf("content=%d: %s", code, body)
			}
			var got api.ChapterContent
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			idx := func(p *int) int {
				if p == nil {
					return -1
				}
				return *p
			}
			if idx(got.Chapter.ChapterIndex) != tc.index || got.Chapter.IsVolume {
				t.Fatalf("wrong chapter %s", body)
			}
			if idx(got.PrevChapterIndex) != tc.prev || idx(got.NextChapterIndex) != tc.next {
				t.Errorf("local readable neighbors mismatch: prev=%d next=%d want %d/%d", idx(got.PrevChapterIndex), idx(got.NextChapterIndex), tc.prev, tc.next)
			}
		})
	}
}
