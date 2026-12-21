//go:build integration

package api_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestOPT16OnlinePagingImageAlternative(t *testing.T) {
	const origin = "https://image-page-label.fixture.invalid"
	const toc = origin + "/toc"
	const first = origin + "/chapter.html"
	const second = origin + "/chapter-2.html"
	for _, tc := range []struct {
		name, nav string
		next      bool
	}{
		{"alt_on_page_icon", `<a href="/chapter-2.html"><img src="/next.svg" alt="下一页"></a>`, true},
		{"alt_on_chapter_icon", `<a rel="next" href="/chapter-2.html"><img src="/next.svg" alt="下一章"></a>`, false},
		{"text_precedes_alt", `<a href="/chapter-2.html">下一页<img alt="下一章"></a>`, true},
		{"aria_precedes_alt", `<a rel="next" aria-label="下一章" href="/chapter-2.html"><img alt="下一页"></a>`, false},
		{"decorative_alt_control", `<a href="/chapter-2.html"><img aria-hidden="true" alt="下一页"></a>`, false},
		{"ambiguous_alts_control", `<a href="/chapter-2.html"><img alt="下一页"><img alt="下一章"></a>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{
				toc:    tocPage(false, []string{"/chapter.html", "/another-chapter.html"}, ""),
				first:  `<p id="body">开端。</p><div class="prenext">` + tc.nav + "</div>",
				second: `<p id="body">续段。</p>`,
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, password := seedUser(t, db)
			token := login(t, base, user, password)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#body@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, tc.name)
			n := mock.Count()
			status, got := getContent(t, base, token, book.String(), "?chapter_index=0")
			want, calls := "开端。", []string{first}
			if tc.next {
				want += "\n续段。"
				calls = append(calls, second)
			}
			if status != http.StatusOK || got.Content != want || !slices.Equal(mock.Calls()[n:], calls) {
				t.Fatalf("OPT16_PAGING_ALT: HTTP=%d body=%q calls=%v want %q %v", status, got.Content, mock.Calls()[n:], want, calls)
			}
		})
	}
}
