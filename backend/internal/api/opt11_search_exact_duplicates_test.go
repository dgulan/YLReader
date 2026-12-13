//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT11ExactDuplicateSourceRowsDoNotHideOtherResults(t *testing.T) {
	const origin = "https://opt11-search-group.fixture.invalid"
	type card struct{ path, name, author, count string }
	a := card{"/one", "Harbor", "Written One", "11000"}
	b := card{"/two", "Harbor Stories", "Written Two", "12000"}
	alternate := card{"/one", "Harbor", "Different Author", "11000"}
	edition := card{"/edition", "Harbor", "Written One", "11000"}
	for _, c := range []struct {
		name          string
		items, wanted []card
	}{
		{"repeated_rows_have_numeric_metadata", []card{a, a, b}, []card{a, b}},
		{"duplicate_before_more_results", []card{a, a, a, b}, []card{a, b}},
		{"same_url_different_author_control", []card{a, alternate, b}, []card{a, alternate}},
		{"same_title_different_url_control", []card{a, edition, b}, []card{a, edition}},
		{"original_unique_order_control", []card{a, b}, []card{a, b}},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := ""
			for _, v := range c.items {
				body += fmt.Sprintf("<article><a href='%s'>%s</a><em>%s</em><small>%s</small></article>", v.path, v.name, v.author, v.count)
			}
			mock := newTOCMock(map[string]string{origin + "/search?searchKey=Harbor&page=1": body})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, `{"search":{"searchUrl":"/search","bookList":"article","name":"a@text","author":"em@text","bookUrl":"a@href","wordCount":"small@text"}}`)
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor&page_size=2", token, nil)
			var result api.SearchResponse
			if err := json.Unmarshal(raw, &result); err != nil || status != http.StatusOK || result.Total != 2 || len(result.Groups) != 1 || len(result.Groups[0].Items) != 2 || len(result.Failures) != 0 || mock.Count() != 1 {
				t.Fatalf("search %d %v %s", status, err, raw)
			}
			for i, want := range c.wanted {
				a := result.Groups[0].Items[i]
				if a.SourceId != src || a.BookUrl != origin+want.path || a.Name != want.name || a.Author == nil || *a.Author != want.author || a.WordCount == nil || fmt.Sprint(*a.WordCount) != want.count {
					t.Fatalf("OPT11_EXACT_SEARCH_DUPLICATE: item %d want %+v got %+v", i, want, a)
				}
			}
		})
	}
}
