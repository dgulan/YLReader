//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOPT09EPUBMainAndAddressReadableBoundaries(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	cases := []struct{ name, markup, want string }{
		{"main_direct_text", "卷首</p><main>书中<em>正文</em></main><p>页尾", "卷首\n\n书中正文\n\n页尾"},
		{"compact_address", "前言</p><div>联系地址：<address>北<em>岸</em>书社</address>致读者</div><p>余韵", "前言\n\n联系地址：\n\n北岸书社\n\n致读者\n\n余韵"},
		{"blocks_already_nested", "序</p><main><p>文章</p><address><p>发行资料</p></address></main><p>终", "序\n\n文章\n\n发行资料\n\n终"},
		{"inline_prose", "在<em>山间</em><span>散步</span>。", "在山间散步。"},
	}
	var ch []epubChapter
	for _, c := range cases {
		ch = append(ch, epubChapter{Title: c.name, Content: c.markup})
	}
	code, raw := importBook(t, base, token, "opt09-reader-boundaries.epub", nil, nil, buildEPUB(t, "章节正文", "合成作者", ch, nil))
	if code != http.StatusCreated {
		t.Fatalf("import %d %s", code, raw)
	}
	book := decodeImport(t, raw)
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out := getContent(t, base, token, book.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", i))
			if code != 200 {
				t.Fatalf("content HTTP %d", code)
			}
			if out.Content != c.name+"\n\n"+c.want {
				t.Fatalf("OPT09_EPUB_NATIVE_BLOCK_RUNON: got %q want %q", out.Content, c.name+"\n\n"+c.want)
			}
		})
	}
}
