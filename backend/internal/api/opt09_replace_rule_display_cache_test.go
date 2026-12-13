//go:build integration

package api_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"slices"
	"testing"
	"yreader/backend/internal/api"
)

func TestOPT09ReplaceRuleLabelsDoNotInvalidateBodyCache(t *testing.T) {
	const host = "https://opt09-rule-cache.fixture.invalid"
	const target = host + "/chapter"
	for _, c := range []struct {
		name, patchName, group, scope, replacement string
		enabled, wantHit                           bool
		wantBody                                   string
	}{
		{"rename_rule", "显示名乙", "分组甲", "content", "新名", true, true, "新名同行。"},
		{"move_to_display_group", "显示名甲", "分组乙", "content", "新名", true, true, "新名同行。"},
		{"content_to_all_preserves_body", "显示名甲", "分组甲", "all", "新名", true, true, "新名同行。"},
		{"different_replacement", "显示名甲", "分组甲", "content", "改名", true, false, "改名同行。"},
		{"disabled_rule", "显示名甲", "分组甲", "content", "新名", false, false, "旧名同行。"},
		{"title_only", "显示名甲", "分组甲", "title", "新名", true, false, "旧名同行。"},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{target}, ""), target: "<p id='content'>旧名同行。</p>"})
			ts, db := newTestServer(t, mock)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "替换规则标签")
			url := base + "/replace-rules"
			data := func(name, group, scope, replacement string, enabled bool) []byte {
				return mustJSON(t, map[string]any{"name": name, "group_name": group, "scope": scope, "pattern": "旧名", "replacement": replacement, "is_enabled": enabled, "order_index": 0})
			}
			code, raw := doJSON(t, http.MethodPost, url, token, data("显示名甲", "分组甲", "content", "新名", true))
			var rule api.ReplaceRule
			if err := json.Unmarshal(raw, &rule); code != 201 || err != nil || rule.Id == uuid.Nil {
				t.Fatalf("seed rule %d %s %v", code, raw, err)
			}
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			if code, out := read(); code != 200 || out.Content != "新名同行。" || out.Cached {
				t.Fatalf("seed cold %d %+v", code, out)
			}
			if code, out := read(); code != 200 || !out.Cached || out.Content != "新名同行。" {
				t.Fatalf("seed warm %d %+v", code, out)
			}
			code, raw = doJSON(t, http.MethodPut, url+"/"+rule.Id.String(), token, data(c.patchName, c.group, c.scope, c.replacement, c.enabled))
			var updated api.ReplaceRule
			if err := json.Unmarshal(raw, &updated); code != 200 || err != nil || updated.Id != rule.Id || updated.Name != c.patchName || opt06Text(updated.GroupName) != c.group {
				t.Fatalf("rule update %d %s %v", code, raw, err)
			}
			n := mock.Count()
			code, out := read()
			expectCalls := []string{}
			if !c.wantHit {
				expectCalls = append(expectCalls, target)
			}
			if code != 200 || out.Cached != c.wantHit || out.Content != c.wantBody || !slices.Equal(mock.Calls()[n:], expectCalls) {
				t.Fatalf("OPT09_RULE_DISPLAY_METADATA_MISSED_CACHE: status=%d cached=%t body=%q fetches=%q want cached=%t body=%q fetches=%q", code, out.Cached, out.Content, mock.Calls()[n:], c.wantHit, c.wantBody, expectCalls)
			}
			n = mock.Count()
			if s, out := read(); s != 200 || !out.Cached || out.Content != c.wantBody || mock.Count() != n {
				t.Fatalf("new cache invalid %d %+v", s, out)
			}
		})
	}
}
