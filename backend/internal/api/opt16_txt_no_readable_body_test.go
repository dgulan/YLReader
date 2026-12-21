//go:build integration

package api_test

import (
	"net/http"
	"testing"
)

func TestOPT16RejectTXTWithNoReadableBody(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
		status, count    int
	}{
		{"chinese_headings_only", "第一章 开始\n\n第二章 结尾\n  \t", "", http.StatusBadRequest, 0},
		{"english_headings_only", "Chapter 1 Opening\n\nChapter 2 Ending\n", "", http.StatusBadRequest, 0},
		{"first_empty_later_body_control", "第一章 空白\n第二章 有正文\n这段应该可读。", "这段应该可读。", http.StatusCreated, 2},
		{"unsegmented_prose_control", "一段没有章节分隔的正文。", "一段没有章节分隔的正文。", http.StatusCreated, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, db := newTestServer(t, mockFetcher{})
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte(tc.text))
			if status != tc.status {
				t.Fatalf("OPT16_EMPTY_TXT_BODY: HTTP=%d want=%d: %s", status, tc.status, raw)
			}
			if status != http.StatusCreated {
				if n := dbInt(t, db, "SELECT count(*) FROM books WHERE user_id=$1", uid); n != 0 {
					t.Fatalf("invalid TXT wrote %d books", n)
				}
				if n := dbInt(t, db, "SELECT count(*) FROM book_sources WHERE user_id=$1 AND book_source_type=3", uid); n != 0 {
					t.Fatalf("invalid TXT allocated %d local sources", n)
				}
				return
			}
			got := decodeImport(t, raw)
			if got.ChapterCount != tc.count {
				t.Fatalf("count=%d want=%d", got.ChapterCount, tc.count)
			}
			query := "?chapter_index=0"
			if tc.count == 2 {
				query = "?chapter_index=1"
			}
			status, body := getContent(t, base, token, got.Book.ID.String(), query)
			if status != http.StatusOK || body.Content != tc.want {
				t.Fatalf("body=%q HTTP=%d want=%q", body.Content, status, tc.want)
			}
		})
	}
}
