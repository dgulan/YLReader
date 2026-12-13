//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT06OnlineHTMLParagraphs(t *testing.T) {
	for _, c := range []struct{ name, markup, want string }{
		{"compact", "<p>一段。</p><p>二段。</p><p>三段。</p>", "一段。\n二段。\n三段。"},
		{"inline-space", "<p>上段。</p> \t <p class='shaded'>下段。</p>", "上段。\n下段。"},
		{"already-separated", "<p>上段。</p>\n<p>下段。</p>", "上段。\n下段。"},
		{"inline-and-br", "<p>前<em>中</em>后<br/>次行。</p>", "前中后\n次行。"},
		{"plain-text", "普通正文。", "普通正文。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			const origin = "https://opt06-para.fixture.invalid"
			const chapter = origin + "/chap/01.html"
			mock := newTOCMock(map[string]string{origin + "/book": tocPage(false, []string{"/chap/01.html"}, ""), chapter: "<div id='content'>" + c.markup + "</div>"})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pass := seedUser(t, pool)
			token := login(t, base, user, pass)
			src := seedSource(t, pool, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@html", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, origin+"/book", "正文段落测试")
			code, res := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if code != http.StatusOK || res.Cached {
				t.Fatalf("fresh content status=%d cached=%v", code, res.Cached)
			}
			if res.Content != c.want {
				t.Fatalf("ONLINE_PARAGRAPH: got %q; want %q", res.Content, c.want)
			}
			code, res = getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if code != http.StatusOK || !res.Cached || res.Content != c.want {
				t.Fatalf("fresh output did not round-trip in cache: %+v", res)
			}
		})
	}
}
