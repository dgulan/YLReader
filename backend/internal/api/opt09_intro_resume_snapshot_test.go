//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
)

func TestOPT09IntroRefreshReturnsConsistentDeferredReadingState(t *testing.T) {
	const host = "https://opt09-intro-deferred.fixture.invalid"
	const details = host + "/book"
	const chapter = host + "/c/1"
	const introduction = "完整简介正文"
	for _, mode := range []string{"deferred_offset_resolved", "no_concurrent_read", "concurrent_user_edit_wins"} {
		t.Run(mode, func(t *testing.T) {
			arrived, release := make(chan struct{}), make(chan struct{})
			released := false
			unblock := func() {
				if !released {
					close(release)
					released = true
				}
			}
			defer unblock()
			mock := mockFetcher{fn: func(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
				var body string
				switch target {
				case details:
					close(arrived)
					select {
					case <-release:
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					body = "<p id='intro'>" + introduction + "</p>"
				case chapter:
					body = "<p>" + strings.Repeat("雪", 100) + "</p>"
				default:
					return nil, fmt.Errorf("unexpected synthetic target %s", target)
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: target, Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}}, Body: []byte(body)}, nil
			}}
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.Books.WithFetcher(mock, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, strings.TrimSuffix(msRules, "}")+",\"bookInfo\":{\"intro\":\"#intro@text\"}}")
			code, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{"source_id": src, "book_url": details, "cover_url": host + "/cover.jpg", "name": "并发回到阅读处"}))
			var b api.Book
			if err := json.Unmarshal(raw, &b); code != 201 || err != nil || b.Id == uuid.Nil {
				t.Fatalf("seed book %d %s", code, raw)
			}
			insertChapters(t, db, b.Id, src, 1, host+"/c/%d")
			path := base + "/books/" + b.Id.String()
			if code, raw := doJSONH(t, http.MethodPut, path+"/progress", token, mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": 0, "chapter_ratio": .25, "chapter_title": "第一章", "normalized_title": "n:1", "client_updated_at": "2025-01-01T00:00:00Z", "device_id": "fixture"}), map[string]string{"If-Match": "\"1\""}); code != 200 {
				t.Fatalf("save fixture %d %s", code, raw)
			}
			readBook := func() api.Book {
				t.Helper()
				status, raw := doJSON(t, http.MethodGet, path, token, nil)
				var book api.Book
				if err := json.Unmarshal(raw, &book); status != 200 || err != nil || book.Progress == nil {
					t.Fatalf("read book %d %s", status, raw)
				}
				return book
			}
			before := readBook()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, path, bytes.NewReader(mustJSON(t, map[string]any{"version": before.Version, "refresh_intro": true})))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			type receipt struct {
				status int
				b      []byte
				err    error
			}
			got := make(chan receipt, 1)
			go func() {
				response, err := ts.Client().Do(req)
				if err != nil {
					got <- receipt{err: err}
					return
				}
				defer response.Body.Close()
				b, err := io.ReadAll(response.Body)
				got <- receipt{response.StatusCode, b, err}
			}()
			select {
			case <-arrived:
			case early := <-got:
				t.Fatalf("refresh returned early %+v", early)
			case <-time.After(3 * time.Second):
				t.Fatal("refresh did not reach substitute")
			}
			switch mode {
			case "deferred_offset_resolved":
				if code, out := getContent(t, base, token, b.Id.String(), "?chapter_index=0"); code != 200 || out.WordCount != 100 {
					t.Fatalf("reading response %d %+v", code, out)
				}
				mid := readBook()
				if mid.Version != before.Version || mid.Progress.CharOffset != 25 || mid.Progress.Version != before.Progress.Version+1 {
					t.Fatalf("deferred progress did not resolve without book metadata version drift %+v", mid)
				}
			case "concurrent_user_edit_wins":
				if code, raw := doJSON(t, http.MethodPatch, path, token, mustJSON(t, map[string]any{"version": before.Version, "intro": "用户已编辑"})); code != 200 {
					t.Fatalf("edit %d %s", code, raw)
				}
			}
			unblock()
			var ret receipt
			select {
			case ret = <-got:
			case <-time.After(3 * time.Second):
				t.Fatal("refresh did not finish")
			}
			if ret.err != nil {
				t.Fatal(ret.err)
			}
			after := readBook()
			if mode == "concurrent_user_edit_wins" {
				if ret.status != 409 || opt06Text(after.Intro) != "用户已编辑" {
					t.Fatalf("update CAS changed: %d %+v", ret.status, after)
				}
				return
			}
			var upd api.Book
			if err := json.Unmarshal(ret.b, &upd); ret.status != 200 || err != nil || upd.Progress == nil || opt06Text(upd.Intro) != introduction || upd.Version != after.Version {
				t.Fatalf("intro result %d %s %v", ret.status, ret.b, err)
			}
			if upd.Progress.CharOffset != after.Progress.CharOffset || upd.Progress.Version != after.Progress.Version || upd.Progress.ChapterIndex != after.Progress.ChapterIndex {
				t.Fatalf("OPT09_INTRO_RESPONSE_STALE_PROGRESS: returned %d/v%d, simultaneous readback %d/v%d", upd.Progress.CharOffset, upd.Progress.Version, after.Progress.CharOffset, after.Progress.Version)
			}
		})
	}
}
