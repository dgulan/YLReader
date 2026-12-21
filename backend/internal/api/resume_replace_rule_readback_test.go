//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestResumeReplaceRuleReplacementReadback(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Error("replace rules must not fetch")
		return nil, fmt.Errorf("unneeded fetch")
	}})
	base := ts.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	p := base + "/replace-rules"
	body := func(value string) []byte {
		return mustJSON(t, map[string]any{"name": "人名替换", "pattern": "(旧)名", "replacement": value, "scope": "content", "is_enabled": true})
	}
	status, raw := doJSON(t, http.MethodPost, p, token, body("新$1名"))
	if status != http.StatusCreated {
		t.Fatalf("post=%d %s", status, raw)
	}
	var rule api.ReplaceRule
	if err := json.Unmarshal(raw, &rule); err != nil {
		t.Fatal(err)
	}
	t.Run("create", func(t *testing.T) {
		var saved string
		if err := pool.QueryRow(t.Context(), "SELECT replacement FROM replace_rules WHERE user_id=$1 AND id=$2", user, rule.Id).Scan(&saved); err != nil || saved != "新$1名" {
			t.Fatalf("independent SQL read=%q %v", saved, err)
		}
		if rule.Replacement != saved {
			t.Errorf("response lost persisted replacement: %q vs %q", rule.Replacement, saved)
		}
	})
	t.Run("update-and-list", func(t *testing.T) {
		status, raw := doJSON(t, http.MethodPut, p+"/"+rule.Id.String(), token, body("第二版"))
		if status != http.StatusOK {
			t.Fatalf("put=%d %s", status, raw)
		}
		var put api.ReplaceRule
		if err := json.Unmarshal(raw, &put); err != nil {
			t.Fatal(err)
		}
		status, raw = doJSON(t, http.MethodGet, p, token, nil)
		if status != http.StatusOK {
			t.Fatalf("list=%d %s", status, raw)
		}
		var list []api.ReplaceRule
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatal(err)
		}
		var saved string
		if err := pool.QueryRow(t.Context(), "SELECT replacement FROM replace_rules WHERE user_id=$1 AND id=$2", user, rule.Id).Scan(&saved); err != nil || saved != "第二版" {
			t.Fatalf("independent SQL read=%q %v", saved, err)
		}
		if len(list) != 1 || put.Id != rule.Id || list[0].Id != rule.Id {
			t.Fatalf("rule identity changed: %s", raw)
		}
		if put.Replacement != saved || list[0].Replacement != saved {
			t.Errorf("response lost persisted replacement: put=%q list=%q SQL=%q", put.Replacement, list[0].Replacement, saved)
		}
	})
}
