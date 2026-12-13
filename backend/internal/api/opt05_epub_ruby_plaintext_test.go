//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT05EPUBRubyPlainText(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	_, name, pw := seedUser(t, db)
	token := login(t, base, name, pw)
	for _, tc := range []struct{ name, content, want string }{
		{"compact_ruby", "<p>读<ruby>漢<rt>かん</rt>字<rt>じ</rt></ruby>。</p>", "读漢(かん)字(じ)。"},
		{"authored_fallback", "<p>读<ruby>漢<rp>【</rp><rt>かん</rt><rp>】</rp></ruby>。</p>", "读漢【かん】。"},
		{"ordinary_inline", "<p>读<em>漢字</em>。</p>", "读漢字。"},
		{"empty_reading", "<p>读<ruby>漢<rt></rt></ruby>。</p>", "读漢。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := buildEPUB(t, tc.name, "Test author", []epubChapter{{Title: "正文", Content: tc.content}}, nil)
			status, raw := importBook(t, base, token, tc.name+".epub", nil, nil, data)
			if status != http.StatusCreated {
				t.Fatalf("import %d: %s", status, raw)
			}
			book := decodeImport(t, raw)
			status, raw = doJSON(t, http.MethodGet, base+"/books/"+book.Book.ID.String()+"/content?chapter_index=0", token, nil)
			var body api.ChapterContent
			if err := json.Unmarshal(raw, &body); err != nil || status != 200 {
				t.Fatalf("content %d %v: %s", status, err, raw)
			}
			want := "正文\n\n" + tc.want
			if body.Content != want {
				t.Fatalf("EPUB_RUBY_PLAINTEXT: got %q; want %q", body.Content, want)
			}
		})
	}
}
