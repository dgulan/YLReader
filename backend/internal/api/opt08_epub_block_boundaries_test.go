//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOPT08EPUBSemanticBlockBoundaries(t *testing.T) {
	ts, db := newTestServer(t, mockFetcher{})
	base := ts.URL + "/api/v1"
	_, u, p := seedUser(t, db)
	token := login(t, base, u, p)
	sections := []struct{ name, html, want string }{
		{"compact_aside", `引言</p><div>注释前<aside epub:type="footnote">注<em>释</em>段</aside>随后</div><p>尾声`, "引言\n\n注释前\n\n注释段\n\n随后\n\n尾声"},
		{"compact_header_footer", `开篇</p><section><header>标题说明</header>故事<em>主体</em><footer>尾页说明</footer></section><p>结束`, "开篇\n\n标题说明\n\n故事主体\n\n尾页说明\n\n结束"},
		{"inline_control", `前<em>后</em><span>同行</span>`, "前后同行"},
		{"standard_block_control", `段首</p><blockquote>引用 <em>正文</em></blockquote><p>段尾`, "段首\n\n引用 正文\n\n段尾"},
	}
	var cs []epubChapter
	for _, tc := range sections {
		cs = append(cs, epubChapter{Title: tc.name, Content: tc.html})
	}
	code, raw := importBook(t, base, token, "semantic-blocks.epub", nil, nil, buildEPUB(t, "结构阅读样本", "合成作者", cs, nil))
	if code != http.StatusCreated {
		t.Fatalf("EPUB import %d %s", code, raw)
	}
	doc := decodeImport(t, raw)
	for index, tc := range sections {
		t.Run(tc.name, func(t *testing.T) {
			code, b := getContent(t, base, token, doc.Book.ID.String(), fmt.Sprintf("?chapter_index=%d", index))
			if code != 200 {
				t.Fatalf("content HTTP %d", code)
			}
			if b.Content != tc.name+"\n\n"+tc.want {
				t.Fatalf("OPT08_EPUB_BLOCK_RUNON: got %q want %q", b.Content, tc.name+"\n\n"+tc.want)
			}
		})
	}
}
