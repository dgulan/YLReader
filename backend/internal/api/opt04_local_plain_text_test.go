//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOPT04LocalPlainText(t *testing.T) {
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	for _, tc := range []struct{ name, text, want string }{
		{"book_title_marks", "信上写着 <回信>，落款在下面。", "信上写着 <回信>，落款在下面。"},
		{"comparison", "例子：1 < 2 且 3 > 2。", "例子：1 < 2 且 3 > 2。"},
		{"whitespace_control", "这是第一行。  \n\n\n下一段。", "这是第一行。\n\n下一段。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := importBook(t, base, token, tc.name+".txt", nil, nil, []byte("第一章 正文\n"+tc.text))
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, content := getContent(t, base, token, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK {
				t.Fatalf("content HTTP=%d", status)
			}
			if !strings.Contains(content.Content, tc.want) {
				t.Fatalf("LOCAL_PLAIN_TEXT: want %q in stored chapter text, got %q", tc.want, content.Content)
			}
			if content.WordCount != utf8.RuneCountInString(content.Content) {
				t.Fatalf("wrong content code point count: got %d for %q", content.WordCount, content.Content)
			}
		})
	}
}
