//go:build integration

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT08SectionLabelIsNotPage(t *testing.T) {
	const origin = "https://opt08-paging.fixture.invalid"
	const first = origin + "/chap/01.html"
	const second = origin + "/chap/01-2.html"
	const next = origin + "/chap/02.html"
	for _, tc := range []struct {
		name, label, aria, href             string
		request, append, redirect, explicit bool
	}{
		{"simplified", "下一节", "", "01-2.html", false, false, false, false},
		{"simplified_short", "下节", "", "01-2.html", false, false, false, false},
		{"simplified_aria", "", "下一节", "01-2.html", false, false, false, false},
		{"visible_section_aria_page", "下节", "下一页", "01-2.html", false, false, false, false},
		{"traditional", "下一節", "", "01-2.html", false, false, false, false},
		{"traditional_short", "下節", "", "01-2.html", false, false, false, false},
		{"visible_page_aria_section", "下一页", "下一节", "01-2.html", true, true, false, false},
		{"page_traditional", "下一頁", "", "01-2.html", true, true, false, false},
		{"page_english", "Next Page", "", "01-2.html", true, true, false, false},
		{"empty_rel_fallback", "", "", "01-2.html", true, true, false, false},
		{"english_chapter", "Next Chapter", "", "01-2.html", false, false, false, false},
		{"host", "下一页", "", "https://other.fixture.invalid/chap/01-2.html", false, false, false, false},
		{"query", "下一页", "", "01-2.html?part=x", false, false, false, false},
		{"known_next", "下一页", "", "02.html", false, false, false, false},
		{"redirect_to_next", "下一页", "", "01-2.html", true, false, true, false},
		{"explicit_rule_unchanged", "下一节", "", "01-2.html", true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const toc = origin + "/book"
			nav := fmt.Sprintf("<div class='prenext'><a class='continue' rel='next' aria-label='%s' href='%s'>%s</a></div>", tc.aria, tc.href, tc.label)
			mock := newTOCMock(map[string]string{toc: tocPage(false, []string{"/chap/01.html", "/chap/02.html"}, ""), first: "<p id='content'>首段</p>" + nav, second: "<p id='content'>第二片段</p>", next: "<p id='content'>下一章</p>"})
			ft := mockFetcher{fn: func(ctx context.Context, url string, h http.Header) (*fetcher.Response, error) {
				res, err := mock.Get(ctx, url, h)
				if err == nil && tc.redirect && url == second {
					res.FinalURL = next
				}
				return res, err
			}}
			server, db := newTestServer(t, ft)
			base := server.URL + "/api/v1"
			uid, user, pass := seedUser(t, db)
			token := login(t, base, user, pass)
			rule := ""
			if tc.explicit {
				rule = ".continue@href"
			}
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", rule))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, "测试书")
			n := mock.Count()
			st, body := getContent(t, base, token, book.String(), "?chapter_index=0")
			wantCalls := []string{first}
			if tc.request {
				wantCalls = append(wantCalls, second)
			}
			want := "首段"
			if tc.append {
				want += "\n第二片段"
			}
			if st != http.StatusOK || body.Chapter.ChapterIndex == nil || *body.Chapter.ChapterIndex != 0 {
				t.Fatalf("chapter API fixture status=%d result=%+v", st, body)
			}
			calls := mock.Calls()[n:]
			t.Logf("request order=%q body=%q", calls, body.Content)
			if !slices.Equal(calls, wantCalls) || body.Content != want {
				t.Fatalf("OPT08_WRONG_SECTION_CONTINUATION: calls=%q want=%q; body=%q want=%q", calls, wantCalls, body.Content, want)
			}
		})
	}
}
