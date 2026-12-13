//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
)

func TestOPT14TOCWhitespaceRequiredRuleFallback(t *testing.T) {
	const origin = "https://toc-rule-compat.example"
	const body = `<ol><li class="legacy"><a href="/old/1">旧版有效章</a></li><li class="modern"><a href="/new/1">新版有效章</a></li></ol>`
	const blank = " \n\t　 "
	cases := []struct {
		name        string
		toc         map[string]string
		title, path string
	}{
		{"blank_list", map[string]string{"chapterList": blank, "chapterName": "a@text", "chapterUrl": "a@href"}, "旧版有效章", "/old/1"},
		{"blank_name", map[string]string{"chapterList": ".legacy", "chapterName": blank, "chapterUrl": "a@href"}, "旧版有效章", "/old/1"},
		{"blank_url", map[string]string{"chapterList": ".legacy", "chapterName": "a@text", "chapterUrl": blank}, "旧版有效章", "/old/1"},
		{"modern_priority", map[string]string{"chapterList": ".modern", "chapterName": "a@text", "chapterUrl": "a@href"}, "新版有效章", "/new/1"},
		{"missing_modern_fields", map[string]string{}, "旧版有效章", "/old/1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{origin + "/toc": body})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			rules, err := json.Marshal(map[string]any{"toc": c.toc, "ruleToc": map[string]string{"chapterList": ".legacy", "chapterName": "a@text", "chapterUrl": "a@href"}})
			if err != nil {
				t.Fatal(err)
			}
			src := seedSource(t, db, uid, origin, string(rules))
			st, b := createBook(t, base, token, "兼容目录", src, origin+"/toc")
			if st != http.StatusCreated {
				t.Fatalf("book HTTP=%d", st)
			}
			st, raw := doJSON(t, http.MethodGet, base+"/books/"+b.ID.String()+"/chapters", token, nil)
			if st != http.StatusOK {
				t.Fatalf("OPT14_TOC_BLANK_RULE: TOC HTTP=%d: %s", st, raw)
			}
			got := decodeWave14[api.ChapterList](t, raw)
			if got.Total != 1 || len(got.Items) != 1 || got.Items[0].Title != c.title || got.Items[0].Url != origin+c.path {
				t.Fatalf("OPT14_TOC_BLANK_RULE: wrong directory %+v", got)
			}
		})
	}
}
