//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT08ChapterCacheFollowsSourceRequestHeader(t *testing.T) {
	const origin = "https://opt08-accept-language.fixture.invalid"
	const chapter = origin + "/chapter"
	const catalog = origin + "/book"
	for _, tc := range []struct {
		name          string
		before, after map[string]any
		old, new      string
		invalidate    bool
	}{
		{"changed", map[string]any{"Accept-Language": "zh-CN"}, map[string]any{"Accept-Language": "ja"}, "简体正文", "日本語本文", true},
		{"added", map[string]any{}, map[string]any{"Accept-Language": "ja"}, "默认正文", "日本語本文", true},
		{"removed", map[string]any{"Accept-Language": "ja"}, map[string]any{}, "日本語本文", "默认正文", true},
		{"case_only", map[string]any{"Accept-Language": "ja"}, map[string]any{"accept-language": "ja"}, "日本語本文", "日本語本文", false},
		{"ignored_header", map[string]any{}, map[string]any{"Connection": "close"}, "默认正文", "默认正文", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			ft := mockFetcher{fn: func(_ context.Context, target string, h http.Header) (*fetcher.Response, error) {
				body := ""
				switch target {
				case catalog:
					body = tocPage(false, []string{"/chapter"}, "")
				case chapter:
					hits.Add(1)
					text := "默认正文"
					switch h.Get("Accept-Language") {
					case "zh-CN":
						text = "简体正文"
					case "ja":
						text = "日本語本文"
					}
					body = "<p id='content'>" + text + "</p>"
				default:
					t.Errorf("unexpected mock target %q", target)
				}
				return &fetcher.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}}, FinalURL: target, Body: []byte(body)}, nil
			}}
			ts, db := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			sourceURL := base + "/sources/" + src.String()
			set := func(want map[string]any) {
				t.Helper()
				st, raw := doJSON(t, http.MethodGet, sourceURL, token, nil)
				var saved api.Source
				if err := json.Unmarshal(raw, &saved); st != 200 || err != nil || saved.Id != src {
					t.Fatalf("source read %d %v", st, err)
				}
				st, raw = doJSON(t, http.MethodPut, sourceURL, token, mustJSON(t, map[string]any{"header": want, "version": saved.Version}))
				if st != 200 {
					t.Fatalf("source header update %d %s", st, raw)
				}
				var got []byte
				if err := db.QueryRow(t.Context(), "select header from book_sources where id=$1 and user_id=$2", src, uid).Scan(&got); err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(got, &m); err != nil || !equalOpt08HeaderMaps(m, want) {
					t.Fatalf("source readback mismatch: %s", got)
				}
			}
			set(tc.before)
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, catalog, "变体书")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			if code, b := read(); code != 200 || b.Cached || b.Content != tc.old {
				t.Fatalf("first read %d %+v", code, b)
			}
			if code, b := read(); code != 200 || !b.Cached || b.Content != tc.old {
				t.Fatalf("baseline cache hit %d %+v", code, b)
			}
			set(tc.after)
			before := hits.Load()
			code, b := read()
			var extra int32
			if tc.invalidate {
				extra = 1
			}
			if code != 200 || b.Content != tc.new || b.Cached == tc.invalidate || hits.Load()-before != extra {
				t.Fatalf("OPT08_STALE_HEADER_VARIANT: status=%d body=%q cache=%t fetch_delta=%d", code, b.Content, b.Cached, hits.Load()-before)
			}
			if code, b = read(); code != 200 || !b.Cached || b.Content != tc.new || hits.Load()-before != extra {
				t.Fatalf("new cache state %d %+v", code, b)
			}
		})
	}
}

func equalOpt08HeaderMaps(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range b {
		if a[k] != v {
			return false
		}
	}
	return true
}
