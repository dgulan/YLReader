//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestOPT04ContentPageLinkChoice(t *testing.T) {
	for _, tc := range []struct {
		name, first, second, want string
		status, count             int
	}{
		{"disabled_single_page_next", "#", "", "Part one.", 200, 1},
		{"last_page_back_to_top", "?page=2#reading", "#top", "Part one.\nPart two.", 200, 2},
		{"normal_second_page", "?page=2#reading", "", "Part one.\nPart two.", 200, 2},
		{"anchor_precedes_real_link", "#top|?page=2#reading", "", "Part one.\nPart two.", 200, 2},
		{"true_duplicate_document", "/chapter", "", "", 422, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const origin = "https://opt04-anchor.fixture.invalid"
			const chapter = origin + "/chapter"
			page := func(content, next string) string {
				out := fmt.Sprintf("<p id='content'>%s</p>", content)
				if next != "" {
					for _, href := range strings.Split(next, "|") {
						out += fmt.Sprintf("<a class='next' href='%s'>Next</a>", href)
					}
				}
				return out
			}
			mock := newTOCMock(map[string]string{
				chapter:             page("Part one.", tc.first),
				chapter + "?page=2": page("Part two.", tc.second),
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, contentRulesJSON("li", "a@text", "a@href", "", "", "#content@text", "a.next@href"))
			status, book := createBook(t, base, token, "Anchor test", src, origin+"/book")
			if status != http.StatusCreated {
				t.Fatalf("create book: %d", status)
			}
			execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'Chapter 1','n:1',$3,'anchor-witness')", book.ID, src, chapter)
			prior := mock.Count()
			status, content := getContent(t, base, token, book.ID.String(), "?chapter_index=0")
			wantURLs := []string{chapter}
			if tc.count == 2 {
				wantURLs = append(wantURLs, chapter+"?page=2")
			}
			if !slices.Equal(mock.Calls()[prior:], wantURLs) {
				t.Errorf("PAGE_LINK_CHOICE: unexpected page requests: %q", mock.Calls()[prior:])
			}
			if status != tc.status || content.Content != tc.want {
				t.Fatalf("PAGE_LINK_CHOICE: want status=%d text=%q; got %d %q", tc.status, tc.want, status, content.Content)
			}
		})
	}
}
