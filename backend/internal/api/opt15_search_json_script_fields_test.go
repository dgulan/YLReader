//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT15SearchJSONFieldsInMoreScripts(t *testing.T) {
	const origin = "https://json-script-fields.fixture.invalid"
	const target = origin + "/search?searchKey=Harbor&page=1"
	const source = `{"おすすめ":[{"name":"Harbor","タイトル":"日本語の本","url":"/one"}],"books":[{"name":"Harbor","책 제목":"도서 A","경로":"/two","Cafe\u0301.titre":"Accent exact","Café.titre":"Accent distinct","url":"/three","书名":"原有漢字","〇号":"既有序号"}]}`
	for _, tc := range []struct{ name, list, title, link, want, path string }{
		{"japanese_root_and_field", `$["おすすめ"][*]`, `$["タイトル"]`, "$.url", "日本語の本", "/one"},
		{"korean_fields", "$.books[*]", `$["책 제목"]`, `$["경로"]`, "도서 A", "/two"},
		{"combining_mark_exact", "$.books[*]", "$[\"Cafe\u0301.titre\"]", "$.url", "Accent exact", "/three"},
		{"precomposed_exact", "$.books[*]", `$["Café.titre"]`, "$.url", "Accent distinct", "/three"},
		{"existing_han_control", "$.books[*]", `$["书名"]`, "$.url", "原有漢字", "/three"},
		{"existing_han_nonletter_control", "$.books[*]", `$["〇号"]`, "$.url", "既有序号", "/three"},
		{"ordinary_path_control", "$.books[*]", "$.name", "$.url", "Harbor", "/three"},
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
			id := seedSource(t, db, uid, origin, string(rules))
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			if status != http.StatusOK || mock.Count() != 1 {
				t.Fatalf("search HTTP=%d calls=%v", status, mock.Calls())
			}
			got := decodeWave14[api.SearchResponse](t, raw)
			if got.Total != 1 || len(got.Groups) != 1 || len(got.Groups[0].Items) != 1 || len(got.Failures) != 0 {
				t.Fatalf("OPT15_JSON_SCRIPT_FIELDS: missing expected source result: %s", raw)
			}
			item := got.Groups[0].Items[0]
			if item.Name != tc.want || item.BookUrl != origin+tc.path || item.SourceId != id {
				t.Fatalf("OPT15_JSON_SCRIPT_FIELDS: incorrect exact member: %s", raw)
			}
		})
	}
}
