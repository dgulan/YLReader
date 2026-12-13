//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT14OnlineAttributedLineBreak(t *testing.T) {
	cases := []struct{ name, html, want string }{
		{"attributed_break", `上句。<br class="verse-break">下句。`, "上句。\n下句。"},
		{"attributed_break_pair", `甲段。<BR data-role="break"/><br class="line">乙段。`, "甲段。\n\n乙段。"},
		{"bare_break_control", `上句。<br/>下句。`, "上句。\n下句。"},
		{"longer_tag_control", `甲<bracket>乙</bracket>丙`, "甲乙丙"},
		{"inline_control", `甲<em class="note">乙</em>丙`, "甲乙丙"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			const host = "https://line-break.fixture.invalid"
			mock := newTOCMock(map[string]string{host + "/toc": tocPage(false, []string{"/chap/1"}, ""), host + "/chap/1": "<div id='content'>" + c.html + "</div>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			source := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@html", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, source, host+"/toc", "正文换行样本")
			path := "?chapter_index=0"
			code, fresh := getContent(t, base, token, bookID.String(), path)
			if code != http.StatusOK || fresh.Cached {
				t.Fatalf("fresh HTTP=%d cached=%v", code, fresh.Cached)
			}
			if fresh.Content != c.want {
				t.Fatalf("OPT14_ATTRIBUTED_BR: got=%q want=%q", fresh.Content, c.want)
			}
			code, saved := getContent(t, base, token, bookID.String(), path)
			if code != http.StatusOK || !saved.Cached || saved.Content != c.want {
				t.Fatalf("cache HTTP=%d cached=%v body=%q", code, saved.Cached, saved.Content)
			}
		})
	}
}
