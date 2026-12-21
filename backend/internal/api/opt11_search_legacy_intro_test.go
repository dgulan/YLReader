//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/sandbox"
)

func TestOPT11SearchDetailRespectsExistingLegacyIntro(t *testing.T) {
	const origin = "https://opt11-intro.fixture.invalid"
	const detail = origin + "/search?searchKey=Harbor&page=1"
	const body = `<h1>Harbor</h1><p id="legacy">旧规则里的完整简介。</p><p id="preferred">结构化规则里的简介。</p>`
	const search = `"search":{"searchUrl":"/search","bookList":"article","name":"a@text","bookUrl":"a@href"}`
	for _, c := range []struct{ name, rules, want string }{
		{"flat_with_current_name", `"bookInfo":{"name":"h1@text"},"ruleBookInfoIntro":"#legacy@text"`, "旧规则里的完整简介。"},
		{"flat_with_older_name", `"ruleBookInfo":{"name":"h1@text"},"ruleBookInfoIntro":"#legacy@text"`, "旧规则里的完整简介。"},
		{"structured_priority_control", `"bookInfo":{"name":"h1@text","intro":"#preferred@text"},"ruleBookInfoIntro":"#legacy@text"`, "结构化规则里的简介。"},
		{"no_intro_control", `"bookInfo":{"name":"h1@text"}`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			mock := newTOCMock(map[string]string{detail: body})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.Books.WithFetcher(mock, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			src := seedSource(t, db, uid, origin, "{"+search+","+c.rules+"}")
			status, raw := doJSON(t, http.MethodGet, base+"/search?keyword=Harbor", token, nil)
			var result api.SearchResponse
			if err := json.Unmarshal(raw, &result); err != nil || status != http.StatusOK || result.Total != 1 || len(result.Groups) != 1 || len(result.Groups[0].Items) != 1 || len(result.Failures) != 0 {
				t.Fatalf("search %d %v %s", status, err, raw)
			}
			item := result.Groups[0].Items[0]
			if item.Name != "Harbor" || item.SourceId != src || item.BookUrl != detail {
				t.Fatalf("search document identity: %+v", item)
			}
			s, add := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{"source_id": src, "name": item.Name, "book_url": item.BookUrl, "cover_url": origin + "/cover.png"}))
			var book api.Book
			if err := json.Unmarshal(add, &book); err != nil || s != http.StatusCreated {
				t.Fatalf("add %d %v %s", s, err, add)
			}
			path := base + "/books/" + book.Id.String()
			s, updated := doJSON(t, http.MethodPatch, path, token, mustJSON(t, map[string]any{"refresh_intro": true, "version": book.Version}))
			var refreshed api.Book
			if err := json.Unmarshal(updated, &refreshed); err != nil || s != http.StatusOK {
				t.Fatalf("intro refresh %d %v %s", s, err, updated)
			}
			intro := func(s *string) string {
				if s == nil {
					return ""
				}
				return *s
			}
			if intro(refreshed.Intro) != c.want {
				t.Fatalf("existing shelf intro applied differently: %s", updated)
			}
			if intro(item.Intro) != c.want {
				t.Fatalf("OPT11_LEGACY_INTRO: search=%q shelf=%q", intro(item.Intro), intro(refreshed.Intro))
			}
		})
	}
}
