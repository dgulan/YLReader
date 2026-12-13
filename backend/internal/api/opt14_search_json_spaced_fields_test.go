//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT14SearchJSONLiteralLabelsWithSpaces(t *testing.T) {
	const origin = "https://json-book-labels.fixture.invalid"
	const target = origin + "/search?searchKey=Harbor&page=1"
	const body = `{"book records":[{"display name":"Harbor Story","display  name":"Harbor Edition","book.link url":"/books/42","book":{"link url":"/decoy"},"toc path":"/books/42/toc","name":"Harbor Story","url":"/books/42","toc":"/books/42/toc"}],"books":[{"name":"Harbor Story","url":"/books/42","toc":"/books/42/toc","display name":"Harbor Story","book.link url":"/books/42","toc path":"/books/42/toc"}]}`
	for _, c := range []struct{ name, list, title, url, toc, want string }{
		{"quoted_row_list", "$[\"book records\"][*]", "$.name", "$.url", "$.toc", "Harbor Story"},
		{"quoted_book_fields", "$.books[*]", "$[\"display name\"]", "$[\"book.link url\"]", "$[\"toc path\"]", "Harbor Story"},
		{"ordinary_path_control", "$.books[*]", "$.name", "$.url", "$.toc", "Harbor Story"},
		{"repeated_space_preserved", "$[\"book records\"][*]", "$[\"display  name\"]", "$[\"book.link url\"]", "$[\"toc path\"]", "Harbor Edition"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{target: body})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, pw := seedUser(t, db)
			token := login(t, base, user, pw)
			rules, err := json.Marshal(map[string]any{"search": map[string]string{"searchUrl": origin + "/search", "bookList": c.list, "name": c.title, "bookUrl": c.url, "tocUrl": c.toc}})
			if err != nil {
				t.Fatal(err)
			}
			seedSource(t, db, uid, origin, string(rules))
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var s api.SearchResponse
			if err := json.Unmarshal(raw, &s); err != nil || status != http.StatusOK || mock.Count() != 1 {
				t.Fatalf("request HTTP=%d err=%v calls=%v response=%s", status, err, mock.Calls(), raw)
			}
			if len(s.Groups) != 1 || len(s.Groups[0].Items) != 1 || s.Total != 1 || len(s.Failures) != 0 {
				t.Fatalf("OPT14_SPACED_JSON_FIELDS: incomplete search %s", raw)
			}
			b := s.Groups[0].Items[0]
			if b.Name != c.want || b.BookUrl != origin+"/books/42" || b.TocUrl == nil || *b.TocUrl != origin+"/books/42/toc" {
				t.Fatalf("OPT14_SPACED_JSON_FIELDS: wrong row %s", raw)
			}
		})
	}
}
