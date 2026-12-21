//go:build integration

package api_test

import (
	"github.com/google/uuid"
	"net/http"
	"testing"
)

func TestOPT14OnlineSceneBreak(t *testing.T) {
	cases := []struct{ name, html, want string }{
		{"plain_rule", "<div>夜深了。<hr>次日，船靠岸。</div>", "夜深了。\n\n次日，船靠岸。"},
		{"attributed_rule", "<div>夜深了。<HR class='scene' />次日，船靠岸。</div>", "夜深了。\n\n次日，船靠岸。"},
		{"single_break_control", "<div>夜深了。<br>次日，船靠岸。</div>", "夜深了。\n次日，船靠岸。"},
		{"inline_control", "<span>夜深</span><em>了。</em>", "夜深了。"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			const host = "https://reader-scenes.fixture.invalid"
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
				t.Fatalf("OPT14_SCENE_BREAK: got=%q want=%q", fresh.Content, c.want)
			}
			code, saved := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if code != http.StatusOK || !saved.Cached || saved.Content != c.want {
				t.Fatalf("readback HTTP=%d cached=%v body=%q", code, saved.Cached, saved.Content)
			}
		})
	}
}
