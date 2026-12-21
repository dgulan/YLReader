//go:build integration

package api_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT10BodySelectorPaddingDoesNotDiscardCachedText(t *testing.T) {
	const origin = "https://opt10-rule-padding.fixture.invalid"
	const toc = origin + "/toc"
	const ch = origin + "/chapter"
	for _, c := range []struct {
		name, oldExpr, newExpr, oldRe, newRe, first, want string
		hit                                               bool
	}{
		{"space_at_both_ends", "p.main@text", "  p.main@text  ", "", "", "甲乙。", "甲乙。", true},
		{"line_breaks_at_both_ends", "p.main@text", "\n\tp.main@text\n", "", "", "甲乙。", "甲乙。", true},
		{"selector_changed_control", "p.main@text", "p.alt@text", "", "", "甲乙。", "第二版。", false},
		{"replacement_pattern_space_is_literal_control", "p.main@text", "p.main@text", "甲##新", " 甲##新", "新乙。", "甲乙。", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{toc: tocPage(false, []string{ch}, ""), ch: `<p class="main">甲乙。</p><p class="alt">第二版。</p>`})
			ts, pool := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, pool)
			token := login(t, base, name, pass)
			rules := func(expr, re string) map[string]any {
				return map[string]any{
					"toc":     map[string]any{"chapterList": "ul.list li", "chapterName": "a@text", "chapterUrl": "a@href"},
					"content": map[string]any{"content": expr, "replaceRegex": re},
				}
			}
			src := seedSource(t, pool, uid, origin, string(mustJSON(t, rules(c.oldExpr, c.oldRe))))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, "正文规则空白")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			status, body := read()
			if status != http.StatusOK || body.Cached || body.Content != c.first {
				t.Fatalf("cold %d %+v", status, body)
			}
			status, body = read()
			if status != http.StatusOK || !body.Cached || body.Content != c.first {
				t.Fatalf("hot %d %+v", status, body)
			}
			url := base + "/sources/" + src.String()
			status, raw := doJSON(t, http.MethodGet, url, token, nil)
			var s api.Source
			if err := json.Unmarshal(raw, &s); err != nil || status != http.StatusOK {
				t.Fatalf("source %d %v %s", status, err, raw)
			}
			status, raw = doJSON(t, http.MethodPut, url, token, mustJSON(t, map[string]any{"version": s.Version, "rules": rules(c.newExpr, c.newRe)}))
			if status != http.StatusOK {
				t.Fatalf("edit %d %s", status, raw)
			}
			before := mock.Count()
			status, body = read()
			wantedRequests := 1
			if c.hit {
				wantedRequests = 0
			}
			if status != http.StatusOK || body.Cached != c.hit || body.Content != c.want || mock.Count()-before != wantedRequests {
				t.Fatalf("OPT10_PADDING_CACHE: HTTP=%d cache=%t body=%q new fetches=%d, expected %t %q %d", status, body.Cached, body.Content, mock.Count()-before, c.hit, c.want, wantedRequests)
			}
		})
	}
}
