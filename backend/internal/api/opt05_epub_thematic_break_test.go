//go:build integration

package api_test

import (
	"net/http"
	"testing"
)

func TestOPT05EPUBThematicBreak(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, user, pass := seedUser(t, db)
	token := login(t, base, user, pass)
	for _, tc := range []struct{ name, html, want string }{
		{"bare_break", "雨停了。<hr/>天亮了。", "雨停了。\n\n天亮了。"},
		{"wrapped_break", "<section>雨停了。<hr/>天亮了。</section>", "雨停了。\n\n天亮了。"},
		{"line_break_still_single", "雨停了。<br/>天亮了。", "雨停了。\n天亮了。"},
		{"inline_span_not_a_boundary", "雨<span>停</span>了。", "雨停了。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			epub := buildEPUB(t, tc.name, "Test author", []epubChapter{{Title: "正文", Content: tc.html}}, nil)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, epub)
			if status != http.StatusCreated {
				t.Fatalf("import HTTP=%d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, view := getContent(t, base, token, book.Book.ID.String(), "?chapter_index=0")
			if status != http.StatusOK {
				t.Fatalf("content HTTP=%d", status)
			}
			if want := "正文\n\n" + tc.want; view.Content != want {
				t.Fatalf("EPUB_THEMATIC_BREAK: got %q want %q", view.Content, want)
			}
		})
	}
}
