//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"net/http"
	"testing"
)

func TestOPT14OnlineAdjacentReadingBlocks(t *testing.T) {
	cases := []struct{ name, html, want string }{
		{"division_paragraphs", `<div class="verse">月落。</div><div class="verse">晨起。</div>`, "月落。\n晨起。"},
		{"list_verses", `<ol><li>江水東流。</li><li class="verse">行人北望。</li></ol>`, "江水東流。\n行人北望。"},
		{"already_separated", "<div>月落。</div>\n<div>晨起。</div>", "月落。\n晨起。"},
		{"normal_paragraph_control", `<p>甲。</p><p>乙。</p>`, "甲。\n乙。"},
		{"inline_control", `<span>月落</span><em>晨起</em>`, "月落晨起"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			const host = "https://reader-blocks.fixture.invalid"
			mock := newTOCMock(map[string]string{host + "/toc": tocPage(false, []string{"/chap/1"}, ""), host + "/chap/1": "<article id='content'>" + c.html + "</article>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			source := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "article#content@html", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, source, host+"/toc", "段落样本")
			code, fresh := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if code != http.StatusOK || fresh.Cached {
				t.Fatalf("fresh HTTP=%d cached=%v", code, fresh.Cached)
			}
			if fresh.Content != c.want {
				t.Fatalf("OPT14_ADJACENT_BLOCK: got=%q want=%q", fresh.Content, c.want)
			}
			code, saved := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if code != http.StatusOK || !saved.Cached || saved.Content != c.want {
				t.Fatalf("readback HTTP=%d cached=%v body=%q", code, saved.Cached, saved.Content)
			}
		})
	}
}
