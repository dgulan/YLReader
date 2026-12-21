//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOPT13EPUBMainReadingBoundaries(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, user, p := seedUser(t, db)
	tok := login(t, base, user, p)
	sections := []struct{ name, body, want string }{
		{"main_before_after", `卷首</p><section>导读<main>正文<em>起笔</em></main>编注</section><p>尾声`, "卷首\n\n导读\n\n正文起笔\n\n编注\n\n尾声"},
		{"inline_control", `开始<em>中段</em><span>结尾</span>`, "开始中段结尾"},
		{"section_control", `卷首</p><section>导读<article>正文<em>起笔</em></article>编注</section><p>尾声`, "卷首\n\n导读\n\n正文起笔\n\n编注\n\n尾声"},
	}
	var book []epubChapter
	for _, s := range sections {
		book = append(book, epubChapter{Title: s.name, Content: s.body})
	}
	st, raw := importBook(t, base, tok, "reading-main.epub", nil, nil, buildEPUB(t, "阅读文结构", "夹具", book, nil))
	if st != http.StatusCreated {
		t.Fatalf("import %d %s", st, raw)
	}
	id := decodeImport(t, raw).Book.ID
	for i, s := range sections {
		t.Run(s.name, func(t *testing.T) {
			st, ch := getContent(t, base, tok, id.String(), fmt.Sprintf("?chapter_index=%d", i))
			if st != 200 {
				t.Fatalf("chapter HTTP=%d", st)
			}
			if want := s.name + "\n\n" + s.want; ch.Content != want {
				t.Fatalf("OPT13_EPUB_MAIN_BOUNDARY: got=%q want=%q", ch.Content, want)
			}
		})
	}
}
