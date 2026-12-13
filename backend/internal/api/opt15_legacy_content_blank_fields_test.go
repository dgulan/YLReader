//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestOPT15LegacyContentRulesWithBlankModernFields(t *testing.T) {
	const host = "https://content-rule-compat.fixture.invalid"
	const toc = host + "/toc"
	const first = host + "/chapter"
	const second = host + "/continuation"
	for _, tc := range []struct {
		name, modernBody, modernNext, legacyBody, legacyNext string
		status                                               int
		want                                                 string
		calls                                                []string
	}{
		{"blank_body", " \t　 ", "", "div.legacy@text", "", http.StatusOK, "旧规则正文。", []string{first}},
		{"blank_next", "div.modern@text", " \n　 ", "div.legacy@text", "a.more@href", http.StatusOK, "新版正文。\n分页正文。", []string{first, second}},
		{"modern_wins", "div.modern@text", "a.not-present@href", "div.legacy@text", "a.more@href", http.StatusOK, "新版正文。", []string{first}},
		{"absent_modern_control", "", "", "div.legacy@text", "a.more@href", http.StatusOK, "旧规则正文。\n第二段旧正文。", []string{first, second}},
		{"no_legacy_body_control", " \t ", "", "", "", http.StatusUnprocessableEntity, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{
				toc:    tocPage(false, []string{"/chapter"}, ""),
				first:  `<div class="modern">新版正文。</div><div class="legacy">旧规则正文。</div><a class="more" href="/continuation">继续阅读</a>`,
				second: `<div class="modern">分页正文。</div><div class="legacy">第二段旧正文。</div>`,
			})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, user, p := seedUser(t, db)
			token := login(t, base, user, p)
			raw, err := json.Marshal(map[string]any{
				"toc":         map[string]string{"chapterList": "ul.list li", "chapterName": "a@text", "chapterUrl": "a@href"},
				"content":     map[string]string{"content": tc.modernBody, "nextContentUrl": tc.modernNext},
				"ruleContent": map[string]string{"content": tc.legacyBody, "nextContentUrl": tc.legacyNext},
			})
			if err != nil {
				t.Fatal(err)
			}
			src := seedSource(t, db, uid, host, string(raw))
			var bookID uuid.UUID
			seedBookWithTOC(t, base, token, &bookID, src, toc, tc.name)
			n := mock.Count()
			status, got := getContent(t, base, token, bookID.String(), "?chapter_index=0")
			calls := mock.Calls()[n:]
			if status != tc.status || !slices.Equal(calls, tc.calls) || (status == http.StatusOK && got.Content != tc.want) {
				t.Fatalf("OPT15_LEGACY_CONTENT_RULES: HTTP=%d body=%q calls=%v want HTTP=%d body=%q calls=%v", status, got.Content, calls, tc.status, tc.want, tc.calls)
			}
		})
	}
}
