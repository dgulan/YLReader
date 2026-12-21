//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func TestOPT06IconContentNextPage(t *testing.T) {
	for _, tc := range []struct {
		name, nav string
		pageTwo   bool
	}{
		{"icon_only_aria_page", "<div class='prenext'><a aria-label='下一页' href='01-2.html'><svg aria-hidden='true'></svg></a></div>", true},
		{"icon_only_aria_chapter", "<div class='prenext'><a rel='next' aria-label='下一章' href='01-2.html'><svg aria-hidden='true'></svg></a></div>", false},
		{"visible_page", "<div class='prenext'><a href='01-2.html'>下一页</a></div>", true},
		{"visible_chapter_wins", "<div class='prenext'><a rel='next' aria-label='下一页' href='01-2.html'>下一章</a></div>", false},
		{"same_filename_gate", "<div class='prenext'><a aria-label='下一页' href='01-3.html'><svg></svg></a></div>", false},
		{"navigation_scope_gate", "<div><a aria-label='下一页' href='01-2.html'><svg></svg></a></div>", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt06-icon-nav.fixture.invalid"
			const first = origin + "/chap/01.html"
			mock := newTOCMock(map[string]string{
				origin + "/book":           tocPage(false, []string{"/chap/01.html", "/chap/02.html"}, ""),
				first:                      "<p id='content'>章頭</p>" + tc.nav,
				origin + "/chap/01-2.html": "<p id='content'>章尾</p>",
				origin + "/chap/01-3.html": "<p id='content'>不可跳頁</p>",
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, username, password := seedUser(t, db)
			token := login(t, base, username, password)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, origin+"/book", "分頁驗證")
			before := mock.Count()
			status, got := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			if status != http.StatusOK || got.Chapter.ChapterIndex == nil || *got.Chapter.ChapterIndex != 0 {
				t.Fatalf("fixture did not read chapter 0: status=%d result=%+v", status, got)
			}
			want, requests := "章頭", 1
			if tc.pageTwo {
				want, requests = "章頭\n章尾", 2
			}
			if got.Content != want || mock.Count()-before != requests {
				t.Fatalf("CONTENT_ICON_NEXT_PAGE: got %q in %d fetches; want %q in %d", got.Content, mock.Count()-before, want, requests)
			}
		})
	}
}
