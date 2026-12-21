//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestOPT16EastAsianContentPageLabels(t *testing.T) {
	const origin = "https://multilingual-pages.fixture.invalid"
	const toc = origin + "/toc"
	const first = origin + "/chapter.html?edition=1"
	const follow = origin + "/chapter-2.html?edition=1"
	const wrong = origin + "/chapter-2.html?edition=2"
	for _, tc := range []struct {
		name, label, rel string
		wrongQuery, keep bool
	}{
		{"japanese_page", "次のページ", "", false, true},
		{"korean_page", "다음\u00a0 페이지", "", false, true},
		{"japanese_chapter", "次の章", "next", false, false},
		{"korean_chapter", "다음 장", "next", false, false},
		{"english_positive_control", "Next page", "", false, true},
		{"wrong_query_control", "次のページ", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := follow
			if tc.wrongQuery {
				target = wrong
			}
			mock := newTOCMock(map[string]string{
				toc:    tocPage(false, []string{"/chapter.html?edition=1", "/independent"}, ""),
				first:  fmt.Sprintf(`<div id="body">一页。</div><div class="prenext"><a rel="%s" href="%s">%s</a></div>`, tc.rel, target, tc.label),
				follow: `<div id="body">续页。</div>`,
				wrong:  `<div id="body">不应该取用的不同版次。</div>`,
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			tok := login(t, base, user, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#body@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, tok, &book, src, toc, tc.name)
			n := mock.Count()
			status, body := getContent(t, base, tok, book.String(), "?chapter_index=0")
			want, calls := "一页。", []string{first}
			if tc.keep {
				want += "\n续页。"
				calls = append(calls, follow)
			}
			if status != http.StatusOK || body.Content != want || !slices.Equal(mock.Calls()[n:], calls) {
				t.Fatalf("OPT16_EAST_ASIAN_PAGES: HTTP=%d body=%q calls=%v want %q %v", status, body.Content, mock.Calls()[n:], want, calls)
			}
		})
	}
}
