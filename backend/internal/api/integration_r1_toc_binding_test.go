//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

// The in-flight refresh and the concurrent mapping creation use the same
// authenticated user's supported APIs. Only the synthetic fetch is held.
func TestIntegrationR1TOCFetchBindingIdentity(t *testing.T) {
	const activeOrigin = "https://integration-r1-active.fixture.invalid"
	const standbyOrigin = "https://integration-r1-standby.fixture.invalid"
	for _, c := range []struct {
		name                            string
		active, add, sameURL, noBinding bool
		want                            int
	}{
		{"same_url_new_standby", false, true, true, false, 422},
		{"different_url_new_standby", false, true, false, false, 422},
		{"unchanged_preview_binding", false, false, false, false, 200},
		{"active_stays_selected", true, true, true, false, 200},
		{"active_url_fallback_without_binding", true, false, false, true, 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			requested, release := make(chan string, 1), make(chan struct{})
			var signal, unblock sync.Once
			defer unblock.Do(func() { close(release) })
			origin := standbyOrigin
			if c.active {
				origin = activeOrigin
			}
			toc := origin + "/catalog"
			if c.noBinding {
				toc = origin + "/primary"
			}
			ft := mockFetcher{fn: func(ctx context.Context, u string, h http.Header) (*fetcher.Response, error) {
				if u != toc {
					return nil, fmt.Errorf("unexpected synthetic URL %q", u)
				}
				signal.Do(func() { requested <- u })
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(tocPage(false, []string{"/chapter/new"}, ""))}, nil
			}}
			server, pool := newTestServer(t, ft)
			base := server.URL + "/api/v1"
			uid, user, password := seedUser(t, pool)
			token := login(t, base, user, password)
			rules := tocRulesJSON("ul.list li", "a@text", "a@href", "", "")
			active := seedSource(t, pool, uid, activeOrigin, rules)
			_, book := createBook(t, base, token, "R1 binding "+c.name, active, activeOrigin+"/primary")
			target := active
			if !c.active {
				target = seedSource(t, pool, uid, origin, rules)
			}
			endpoint := base + "/books/" + book.ID.String()
			addMapping := func(url, tocURL string) uuid.UUID {
				t.Helper()
				status, raw := doJSON(t, http.MethodPost, endpoint+"/mappings", token, mustJSON(t, map[string]any{"source_id": target, "book_url": url, "toc_url": tocURL}))
				var result struct{ ID uuid.UUID }
				if status != 201 || json.Unmarshal(raw, &result) != nil || result.ID == uuid.Nil {
					t.Fatalf("public mapping creation: status=%d result=%s", status, raw)
				}
				return result.ID
			}
			var a, b uuid.UUID
			if c.noBinding {
				// Legal legacy state: the book still carries its active URL. All schema
				// constraints remain enabled; no rows reference this binding's ID.
				tag, err := pool.Exec(ctx, "DELETE FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", book.ID, target)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("fallback seed: %v %v", tag, err)
				}
			} else if c.active {
				err := pool.QueryRow(ctx, "UPDATE book_source_mappings SET toc_url=$3 WHERE book_id=$1 AND source_id=$2 AND sync_status='active' RETURNING id", book.ID, target, toc).Scan(&a)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				a = addMapping(origin+"/book-A", toc)
			}
			if !c.active && c.add {
				// Existing reading state belongs to the unchanged active source.
				if _, err := pool.Exec(ctx, "INSERT INTO reading_progress (user_id,book_id,chapter_index,char_offset,chapter_title,version) VALUES ($1,$2,0,17,'synthetic',3)", uid, book.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, "INSERT INTO bookmarks (user_id,book_id,chapter_index,char_offset,chapter_title) VALUES ($1,$2,0,17,'synthetic')", uid, book.ID); err != nil {
					t.Fatal(err)
				}
			}
			ro, err := pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer ro.Release()
			mr := repository.NewMappingRepository()
			selected := func(want uuid.UUID) {
				t.Helper()
				got, err := mr.GetBySourceID(ctx, ro, uid, book.ID, target)
				if want == uuid.Nil {
					if err != repository.ErrNotFound {
						t.Fatalf("expected no binding, err=%v", err)
					}
				} else if err != nil || got == nil || got.ID != want {
					t.Fatalf("expected selector %s, got %+v / %v", want, got, err)
				}
			}
			type snapshot struct{ book, chapters, progress, marks, bindings string }
			read := func() snapshot {
				t.Helper()
				const q = "SELECT to_jsonb(b)::text, " +
					"COALESCE((SELECT jsonb_agg(to_jsonb(c) ORDER BY c.source_id,c.sort_order) FROM chapters c WHERE c.book_id=b.id),'[]'::jsonb)::text, " +
					"COALESCE((SELECT jsonb_agg(to_jsonb(p) ORDER BY p.user_id) FROM reading_progress p WHERE p.book_id=b.id),'[]'::jsonb)::text, " +
					"COALESCE((SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM bookmarks m WHERE m.book_id=b.id),'[]'::jsonb)::text, " +
					"COALESCE((SELECT jsonb_agg(to_jsonb(s) ORDER BY s.id) FROM book_source_mappings s WHERE s.book_id=b.id),'[]'::jsonb)::text " +
					"FROM books b WHERE b.id=$1 AND b.user_id=$2"
				var s snapshot
				if err := ro.QueryRow(ctx, q, book.ID, uid).Scan(&s.book, &s.chapters, &s.progress, &s.marks, &s.bindings); err != nil {
					t.Fatal(err)
				}
				return s
			}
			printSnapshot := func(label string, s snapshot) {
				t.Logf("%s book=%s chapters=%s progress=%s bookmarks=%s mappings=%s", label, s.book, s.chapters, s.progress, s.marks, s.bindings)
			}
			statsFor := func(id uuid.UUID) [3]string {
				t.Helper()
				var s [3]string
				if err := ro.QueryRow(ctx, "SELECT COALESCE(last_synced_at::text,''), total_chapters::text, COALESCE(latest_chapter_title,'') FROM book_source_mappings WHERE id=$1", id).Scan(&s[0], &s[1], &s[2]); err != nil {
					t.Fatal(err)
				}
				return s
			}
			selected(a)
			before := read()
			printSnapshot("BEFORE_FETCH", before)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/chapters?refresh=true&source_id="+target.String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			type response struct {
				status int
				body   []byte
				err    error
			}
			done := make(chan response, 1)
			go func() {
				resp, err := server.Client().Do(req)
				if err != nil {
					done <- response{err: err}
					return
				}
				defer resp.Body.Close()
				raw, err := io.ReadAll(io.LimitReader(resp.Body, 65536))
				done <- response{resp.StatusCode, raw, err}
			}()
			select {
			case got := <-requested:
				t.Logf("FETCH_BLOCKED url=%s selected=%s", got, a)
			case early := <-done:
				t.Fatalf("request never reached synthetic fetch: %d %s %v", early.status, early.body, early.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if c.add {
				next := toc
				if !c.sameURL {
					next = origin + "/other-directory"
				}
				b = addMapping(origin+"/book-B", next)
				if b == a {
					t.Fatal("new binding shares the old identity")
				}
			}
			selectedAfter := a
			if c.add && !c.active {
				selectedAfter = b
			}
			selected(selectedAfter)
			mid := read()
			printSnapshot("AFTER_LEGAL_CONCURRENT_COMMIT", mid)
			if before.book != mid.book || before.chapters != mid.chapters || before.progress != mid.progress || before.marks != mid.marks {
				t.Fatal("concurrent write affected more than mapping creation")
			}
			var aMid, bMid [3]string
			if a != uuid.Nil {
				aMid = statsFor(a)
			}
			if b != uuid.Nil {
				bMid = statsFor(b)
			}
			unblock.Do(func() { close(release) })
			var resp response
			select {
			case resp = <-done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if resp.err != nil {
				t.Fatal(resp.err)
			}
			t.Logf("REFRESH_RESPONSE %d %s", resp.status, resp.body)
			after := read()
			printSnapshot("AFTER_REFRESH", after)
			if resp.status != c.want {
				if c.name == "same_url_new_standby" && b != uuid.Nil && resp.status == 200 && statsFor(b) != bMid {
					t.Errorf("STALE_CATALOG_WRITTEN_TO_NEW_BINDING B before=%v after=%v", bMid, statsFor(b))
				} else {
					t.Errorf("unexpected result: %d want %d", resp.status, c.want)
				}
			}
			if c.want == 422 {
				var detail struct{ Error struct{ Code string } }
				if resp.status == 422 && (json.Unmarshal(resp.body, &detail) != nil || detail.Error.Code != "relocation_failed") {
					t.Errorf("expected exact relocation_failed, got %s", resp.body)
				}
				if mid != after {
					t.Errorf("stale refresh committed changes after the concurrent mapping commit")
				}
			} else {
				var result chapterListResp
				if resp.status == 200 && (json.Unmarshal(resp.body, &result) != nil || result.SourceID != target || result.Total != 1 || len(result.Items) != 1 || result.Items[0].Url != origin+"/chapter/new") {
					t.Errorf("successful refresh produced incorrect directory: %s", resp.body)
				}
				if a != uuid.Nil && statsFor(a)[0] == aMid[0] {
					t.Error("the fetched binding did not get its refresh timestamp")
				}
				if b != uuid.Nil && statsFor(b) != bMid {
					t.Errorf("unfetched binding was updated")
				}
				if mid.progress != after.progress || mid.marks != after.marks || (!c.active && mid.book != after.book) {
					t.Error("unrelated state changed")
				}
			}
		})
	}
}
