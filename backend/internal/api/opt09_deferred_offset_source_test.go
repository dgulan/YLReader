//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestOPT09DeferredOffsetDoesNotPublishFromOldSourceRevision(t *testing.T) {
	const host = "https://opt09-offset-source.fixture.invalid"
	const catalog = host + "/catalog"
	const chapter = host + "/chapter"
	for _, mode := range []string{"changed_source", "stable_source", "newer_client_save"} {
		t.Run(mode, func(t *testing.T) {
			arrived, release := make(chan struct{}), make(chan struct{})
			opened := false
			unblock := func() {
				if !opened {
					close(release)
					opened = true
				}
			}
			defer unblock()
			var n atomic.Int32
			ft := mockFetcher{fn: func(ctx context.Context, target string, h http.Header) (*fetcher.Response, error) {
				var content string
				switch target {
				case catalog:
					content = tocPage(false, []string{chapter}, "")
				case chapter:
					if n.Add(1) == 1 {
						close(arrived)
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					size := 100
					if h.Get("Accept-Language") == "ja" {
						size = 200
					}
					content = "<p id='content'>" + strings.Repeat("雨", size) + "</p>"
				default:
					return nil, fmt.Errorf("unexpected synthetic URL %q", target)
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(content), Header: http.Header{"Content-Type": []string{"text/html; charset=utf-8"}}}, nil
			}}
			ts, db := newTestServer(t, ft)
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, catalog, "书源版本与续读偏移")
			path := base + "/books/" + book.String()
			save := func(v, offset int) {
				t.Helper()
				s, b := doJSONH(t, http.MethodPut, path+"/progress", token, mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": offset, "chapter_ratio": .25, "chapter_title": "第一章", "normalized_title": "n:1", "client_updated_at": "2025-01-01T00:00:00Z", "device_id": "fixture"}), map[string]string{"If-Match": fmt.Sprintf("\"%d\"", v)})
				if s != 200 {
					t.Fatalf("save %d %s", s, b)
				}
			}
			read := func() api.Progress {
				t.Helper()
				s, b := doJSON(t, http.MethodGet, path+"/progress", token, nil)
				var out api.Progress
				if err := json.Unmarshal(b, &out); s != 200 || err != nil {
					t.Fatalf("progress %d %s", s, b)
				}
				return out
			}
			save(1, 0)
			before := read()
			url := path + "/content?chapter_index=0"
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			type receipt struct {
				status int
				b      []byte
				err    error
			}
			result := make(chan receipt, 1)
			go func() {
				response, err := ts.Client().Do(req)
				if err != nil {
					result <- receipt{err: err}
					return
				}
				defer response.Body.Close()
				b, err := io.ReadAll(response.Body)
				result <- receipt{response.StatusCode, b, err}
			}()
			select {
			case <-arrived:
			case early := <-result:
				t.Fatalf("read returned before mock %+v", early)
			case <-time.After(3 * time.Second):
				t.Fatal("did not reach substitute")
			}
			if mode == "newer_client_save" {
				save(before.Version, 13)
			}
			if mode == "changed_source" {
				sp := base + "/sources/" + src.String()
				st, b := doJSON(t, http.MethodGet, sp, token, nil)
				var source api.Source
				if err := json.Unmarshal(b, &source); st != 200 || err != nil {
					t.Fatalf("read source %d %s", st, b)
				}
				st, b = doJSON(t, http.MethodPut, sp, token, mustJSON(t, map[string]any{"version": source.Version, "header": map[string]any{"Accept-Language": "ja"}}))
				if st != 200 {
					t.Fatalf("source update %d %s", st, b)
				}
			}
			unblock()
			var out receipt
			select {
			case out = <-result:
			case <-time.After(3 * time.Second):
				t.Fatal("first read did not finish")
			}
			var body chapterContentResp
			if err := json.Unmarshal(out.b, &body); out.err != nil || out.status != 200 || err != nil || body.WordCount != 100 {
				t.Fatalf("in-flight reader contract changed %d %s %v", out.status, out.b, out.err)
			}
			current := read()
			expectedOffset, delta := 25, 1
			switch mode {
			case "changed_source":
				expectedOffset, delta = 0, 0
			case "newer_client_save":
				expectedOffset = 13
			}
			if current.CharOffset != expectedOffset || current.Version != before.Version+delta {
				t.Errorf("OPT09_OLD_SOURCE_PUBLISHED_OFFSET: got %d/v%d, want %d/v%d", current.CharOffset, current.Version, expectedOffset, before.Version+delta)
			}
			if mode == "changed_source" {
				st, body := getContent(t, base, token, book.String(), "?chapter_index=0")
				if st != 200 || body.WordCount != 200 || body.Cached {
					t.Fatalf("new source read %d %+v", st, body)
				}
				current = read()
				if current.CharOffset != 50 || current.Version != before.Version+1 {
					t.Errorf("OPT09_OLD_SOURCE_PUBLISHED_OFFSET: updated text should resolve fresh offset, got %d/v%d", current.CharOffset, current.Version)
				}
			}
		})
	}
}
