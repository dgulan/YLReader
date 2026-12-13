//go:build integration

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"yreader/backend/internal/engine/fetcher"
)

func TestOPT04NextChapterHostCase(t *testing.T) {
	const origin = "https://opt04-nextchapter.fixture.invalid"
	const folded = "https://OPT04-NEXTCHAPTER.fixture.invalid"
	const first = origin + "/chapter-1"
	for _, tc := range []struct {
		name, href, final, want string
		calls                   []string
	}{
		{"explicit_host_case", folded + "/Chapter-2", "", "Opening.", []string{first}},
		{"redirect_host_case", origin + "/continue", folded + "/Chapter-2", "Opening.", []string{first, origin + "/continue"}},
		{"ordinary_next_chapter", origin + "/Chapter-2", "", "Opening.", []string{first}},
		{"case_sensitive_path_continues", folded + "/chapter-2", "", "Opening.\nActual continuation.", []string{first, folded + "/chapter-2"}},
		{"distinct_query_continues", folded + "/Chapter-2?page=2", "", "Opening.\nActual continuation.", []string{first, folded + "/Chapter-2?page=2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			mock := mockFetcher{fn: func(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
				calls = append(calls, target)
				switch target {
				case first:
					return &fetcher.Response{StatusCode: 200, FinalURL: first, Body: []byte(fmt.Sprintf("<p id='content'>Opening.</p><a class='next' href='%s'>Next</a>", tc.href))}, nil
				case tc.href:
					final := target
					text := "Actual continuation."
					if tc.final != "" {
						final = tc.final
						text = "The next chapter starts."
					}
					if target == folded+"/Chapter-2" {
						text = "The next chapter starts."
					}
					return &fetcher.Response{StatusCode: 200, FinalURL: final, Body: []byte("<p id='content'>" + text + "</p>")}, nil
				default:
					return nil, fmt.Errorf("unexpected upstream URL %q", target)
				}
			}}
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pw := seedUser(t, db)
			token := login(t, base, name, pw)
			src := seedSource(t, db, uid, origin, contentRulesJSON("li", "a@text", "a@href", "", "", "#content@text", "a.next@href"))
			status, book := createBook(t, base, token, "Case boundaries", src, origin+"/book")
			if status != http.StatusCreated {
				t.Fatalf("create book %d", status)
			}
			execWave14(t, db, `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash)
             VALUES($1,$2,0,0,'Chapter 1','n:1',$3,'chapter-case-1'),($1,$2,1,1,'Chapter 2','n:2',$4,'chapter-case-2')`, book.ID, src, first, origin+"/Chapter-2")
			calls = nil
			status, body := getContent(t, base, token, book.ID.String(), "?chapter_index=0")
			if status != 200 || body.Content != tc.want || !slices.Equal(calls, tc.calls) {
				t.Fatalf("NEXT_CHAPTER_HOST_CASE: status=%d got text=%q calls=%q, want text=%q calls=%q", status, body.Content, calls, tc.want, tc.calls)
			}
		})
	}
}
