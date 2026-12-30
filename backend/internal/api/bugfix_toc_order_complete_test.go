//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"

	"yreader/backend/internal/engine/fetcher"
)

func TestIntegrationTOCOrderCompleteBookInfoAndAtomicConflict(t *testing.T) {
	const origin = "https://toc-qualification.fixture.invalid"
	var mu sync.Mutex
	mode := "normal"
	var calls []string
	ft := mockFetcher{fn: func(_ context.Context, u string, _ http.Header) (*fetcher.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, u)
		var body string
		switch u {
		case origin + "/book":
			body = `<li><a href="/new">latest</a></li><a class="catalog" href="/full">all</a>`
		case origin + "/full":
			if mode == "conflict" {
				body = `<li><a href="/b">B</a></li><li><a href="/a">A</a></li><li><a href="/a">Different</a></li><li><a href="/c">C</a></li>`
			} else if mode == "broken" {
				body = `<li><a href="/a">A</a></li><option value="/more">more</option>`
			} else {
				body = `<li><a href="/c">C</a></li><li><a href="/a">A</a></li><li><a href="/b">B</a></li><li><a href="/c">C</a></li>`
			}
		case origin + "/more":
			return nil, fetcher.ErrUpstreamError
		case origin + "/explicit":
			body = `<li><a href="/a">A</a></li><li><a href="/b">B</a></li><li><a href="/c">C</a></li><a class="catalog" href="/must-not-fetch">ignored</a>`
		default:
			return nil, fmt.Errorf("unexpected fixture request")
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(body)}, nil
	}}
	var pool *pgxpool.Pool
	var uid uuid.UUID
	var request func(string, string, []byte) (int, []byte)
	if os.Getenv("TOC_ORDER_BROWSER_V2") == "1" {
		// The published V2 schema uses opaque browser sessions, not the
		// historical JWT test router. Exercise the real browser TLS boundary.
		pool = testutil.TestPool(t)
		var user, pw string
		uid, user, pw = seedUser(t, pool)
		sessions, err := service.NewBrowserSessions(pool, 30)
		if err != nil {
			t.Fatal(err)
		}
		store, err := storage.NewLocalFS(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewUnstartedServer(nil)
		t.Cleanup(srv.Close)
		auth, err := api.NewBrowserAuth(sessions, "https://"+srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		srv.Config.Handler = api.NewServer(api.Deps{Books: service.NewBookService(pool, store, nil), TOC: service.NewTOCService(pool, ft, nil)}).BrowserHandler(auth)
		srv.StartTLS()
		var cookie *http.Cookie
		var session string
		request = func(method, path string, body []byte) (int, []byte) {
			t.Helper()
			req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+"/api/v1"+path, strings.NewReader(string(body)))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Origin", srv.URL)
			req.Header.Set("X-YLReader-CSRF", "1")
			req.Header.Set("Content-Type", "application/json")
			if cookie != nil {
				req.AddCookie(cookie)
				req.Header.Set("X-YLReader-Account", uid.String())
				req.Header.Set("X-YLReader-Session", session)
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if path == "/auth/login" {
				for _, c := range resp.Cookies() {
					if c.Name == "__Host-ylreader_sid" {
						cookie = c
					}
				}
				session = resp.Header.Get("X-YLReader-Session")
			}
			return resp.StatusCode, raw
		}
		status, raw := request(http.MethodPost, "/auth/login", mustJSON(t, map[string]any{"username": user, "password": pw}))
		if status != 200 || cookie == nil || session == "" {
			t.Fatalf("browser login failed: %d %s", status, raw)
		}
	} else {
		srv, p := newTestServer(t, ft)
		pool = p
		base := srv.URL + "/api/v1"
		var user, pw string
		uid, user, pw = seedUser(t, pool)
		token := login(t, base, user, pw)
		request = func(method, path string, body []byte) (int, []byte) { return doJSON(t, method, base+path, token, body) }
	}
	src := seedSource(t, pool, uid, origin, `{"bookInfo":{"tocUrl":"a.catalog@href"},"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href","nextTocUrl":"option@value"}}`)
	var book createdBook
	status, raw := request(http.MethodPost, "/books", mustJSON(t, map[string]any{"name": "Synthetic full TOC", "author": "fixture", "source_id": src.String(), "book_url": origin + "/book"}))
	if (status != 200 && status != 201) || json.Unmarshal(raw, &book) != nil || book.ID == uuid.Nil {
		t.Fatalf("create book status=%d %s", status, raw)
	}
	readChapters := func() (int, w56ChapterListResp, []byte) {
		status, raw := request(http.MethodGet, "/books/"+book.ID.String()+"/chapters?refresh=true", nil)
		var list w56ChapterListResp
		if status == 200 {
			if err := json.Unmarshal(raw, &list); err != nil {
				t.Fatal(err)
			}
		}
		return status, list, raw
	}

	ctx := t.Context()
	refresh := func(want ...string) {
		t.Helper()
		status, list, raw := readChapters()
		if status != 200 {
			t.Fatalf("refresh status=%d %s", status, raw)
		}
		var titles []string
		for i, ch := range list.Items {
			if ch.ChapterIndex == nil || *ch.ChapterIndex != i || ch.SortOrder != i {
				t.Fatalf("order %+v", ch)
			}
			titles = append(titles, ch.Title)
		}
		if !reflect.DeepEqual(titles, want) || list.Total != len(want) {
			t.Fatalf("titles=%v total=%d", titles, list.Total)
		}
	}
	takeCalls := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), calls...)
		calls = nil
		return out
	}
	snapshot := func() string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, `SELECT jsonb_build_array(to_jsonb(b),(SELECT jsonb_agg(to_jsonb(c) ORDER BY c.sort_order) FROM chapters c WHERE c.book_id=b.id),(SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM book_source_mappings m WHERE m.book_id=b.id),(SELECT jsonb_agg(to_jsonb(p)) FROM reading_progress p WHERE p.book_id=b.id))::text FROM books b WHERE b.id=$1`, book.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	refresh("A", "B", "C")
	if got := takeCalls(); !reflect.DeepEqual(got, []string{origin + "/book", origin + "/full"}) {
		t.Fatalf("initial calls=%v", got)
	}
	// A duplicate with a different title keeps its last metadata and the saved offset.
	if _, err := pool.Exec(ctx, `INSERT INTO reading_progress (user_id,book_id,chapter_index,char_offset,chapter_title,version) VALUES ($1,$2,0,8,'A',1)`, uid, book.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	mode = "conflict"
	mu.Unlock()
	refresh("B", "Different", "C")
	var relocated bool
	if err := pool.QueryRow(ctx, `SELECT chapter_index=1 AND char_offset=8 AND chapter_title='Different'
		FROM reading_progress WHERE user_id=$1 AND book_id=$2`, uid, book.ID).Scan(&relocated); err != nil || !relocated {
		t.Fatalf("saved position lost: relocated=%v err=%v", relocated, err)
	}
	takeCalls()
	before := snapshot()
	mu.Lock()
	mode = "broken"
	mu.Unlock()
	if status, _, _ := readChapters(); status == 200 || snapshot() != before {
		t.Fatalf("broken pagination changed the catalogue, status=%d", status)
	}
	takeCalls()
	mu.Lock()
	mode = "normal"
	mu.Unlock()
	if _, err := pool.Exec(ctx, `UPDATE book_source_mappings SET toc_url=$3 WHERE book_id=$1 AND source_id=$2`, book.ID, src, origin+"/explicit"); err != nil {
		t.Fatal(err)
	}
	refresh("A", "B", "C")
	if got := takeCalls(); !reflect.DeepEqual(got, []string{origin + "/explicit"}) {
		t.Fatalf("explicit mapping calls=%v", got)
	}
}
