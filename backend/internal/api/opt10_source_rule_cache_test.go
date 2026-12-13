//go:build integration

package api_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT10UnrelatedSourceRulesKeepQualifiedBodyCache(t *testing.T) {
	const host = "https://opt10-source-metadata.fixture.invalid"
	const toc = host + "/catalog"
	const chapter = host + "/chapter"
	for _, c := range []struct {
		name, newBody, newSearch, newTOC, want string
		reuse                                  bool
	}{
		{"search_rule_only", "p.main@text", "/changed-search", "ul.list li", "第一版。", true},
		{"toc_rule_only", "p.main@text", "/search", "ul.alternate li", "第一版。", true},
		{"actual_content_rule", "p.alt@text", "/search", "ul.list li", "第二版。", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{toc: tocPage(false, []string{chapter}, ""), chapter: "<p class='main'>第一版。</p><p class='alt'>第二版。</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			rules := func(body, search, list string) map[string]any {
				return map[string]any{
					"toc":     map[string]any{"chapterList": list, "chapterName": "a@text", "chapterUrl": "a@href"},
					"search":  map[string]any{"searchUrl": search, "bookList": "article.book", "name": "a@text", "bookUrl": "a@href"},
					"content": map[string]any{"content": body},
				}
			}
			src := seedSource(t, db, uid, host, string(mustJSON(t, rules("p.main@text", "/search", "ul.list li"))))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, "书源规则读回")
			get := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			if code, out := get(); code != 200 || out.Cached || out.Content != "第一版。" {
				t.Fatalf("first %d %+v", code, out)
			}
			if code, out := get(); code != 200 || !out.Cached || out.Content != "第一版。" {
				t.Fatalf("warm %d %+v", code, out)
			}
			sourceURL := base + "/sources/" + src.String()
			code, b := doJSON(t, http.MethodGet, sourceURL, token, nil)
			var detail api.Source
			if err := json.Unmarshal(b, &detail); err != nil || code != 200 {
				t.Fatalf("source fixture %d %s", code, b)
			}
			code, b = doJSON(t, http.MethodPut, sourceURL, token, mustJSON(t, map[string]any{"version": detail.Version, "rules": rules(c.newBody, c.newSearch, c.newTOC)}))
			if code != 200 {
				t.Fatalf("update source %d %s", code, b)
			}
			n := mock.Count()
			code, out := get()
			want := 0
			if !c.reuse {
				want = 1
			}
			if code != 200 || out.Content != c.want || out.Cached != c.reuse || mock.Count()-n != want {
				t.Fatalf("OPT10_BODY_CACHE_DEPENDS_ON_UNRELATED_RULE: status=%d hit=%t body=%q additional=%d want %t %q %d", code, out.Cached, out.Content, mock.Count()-n, c.reuse, c.want, want)
			}
			if code, out := get(); code != 200 || !out.Cached || out.Content != c.want {
				t.Fatalf("warm read after change %d %+v", code, out)
			}
		})
	}
}
