//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT16JSONBracketLayout(t *testing.T) {
	const origin = "https://json-bracket-layout.fixture.invalid"
	const target = origin + "/search?searchKey=Harbor&page=1"
	const source = `{"書目":[{"title":"Harbor","labels":["第一","第二"],"book.path":"/book"}],"entries":[{"title":"Harbor","labels":["普通","索引"],"url":"/book"}]}`
	for _, tc := range []struct{ name, list, title, link, want string }{
		{"spaced_array_projection", "$.entries[\t * ]", "$.title", "$.url", "Harbor"},
		{"spaced_index", "$.entries[*]", "$.labels[ 1\t ]", "$.url", "索引"},
		{"spaced_literal_member", "$[ \"書目\" ][*]", "$.labels[1]", "$[\t\"book.path\"\t]", "第二"},
		{"compact_control", "$.entries[*]", "$.labels[1]", "$.url", "索引"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{target: source})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, password := seedUser(t, db)
			token := login(t, base, user, password)
			rules, err := json.Marshal(map[string]any{"search": map[string]string{
				"searchUrl": origin + "/search", "bookList": tc.list, "name": tc.title, "bookUrl": tc.link,
			}})
			if err != nil {
				t.Fatal(err)
			}
			seedSource(t, db, uid, origin, string(rules))
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			if status != http.StatusOK || mock.Count() != 1 {
				t.Fatalf("search HTTP=%d calls=%v", status, mock.Calls())
			}
			out := decodeWave14[api.SearchResponse](t, raw)
			if out.Total != 1 || len(out.Groups) != 1 || len(out.Groups[0].Items) != 1 || len(out.Failures) != 0 {
				t.Fatalf("OPT16_JSON_BRACKET_LAYOUT: missing expected result: %s", raw)
			}
			item := out.Groups[0].Items[0]
			if item.Name != tc.want || item.BookUrl != origin+"/book" {
				t.Fatalf("OPT16_JSON_BRACKET_LAYOUT: wrong literal field: %s", raw)
			}
		})
	}
}
