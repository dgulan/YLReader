//go:build integration

package api_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

type wave16TraceKey struct{}

type wave16WriteTrace struct {
	armed   atomic.Bool
	ready   chan uint32
	proceed chan struct{}
}

func (tr *wave16WriteTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "UPDATE books SET") &&
		strings.Contains(data.SQL, "normalized_name = COALESCE") && tr.armed.CompareAndSwap(true, false) {
		return context.WithValue(ctx, wave16TraceKey{}, true)
	}
	return ctx
}

func (tr *wave16WriteTrace) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(wave16TraceKey{}) != true || data.Err != nil || data.CommandTag.RowsAffected() != 1 {
		return
	}
	tr.ready <- conn.PgConn().PID()
	select {
	case <-tr.proceed:
	case <-ctx.Done():
	}
}

type wave16Response struct {
	status int
	body   []byte
	err    error
}

func wave16HTTP(ctx context.Context, method, endpoint, token string, data []byte) wave16Response {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return wave16Response{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return wave16Response{err: err}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return wave16Response{status: res.StatusCode, body: b, err: err}
}

func TestWave16BookMetadataWriteResponse(t *testing.T) {
	for _, action := range []string{"edit", "delete"} {
		t.Run(action, func(t *testing.T) {
			trace := &wave16WriteTrace{ready: make(chan uint32, 1), proceed: make(chan struct{})}
			server, pool := newTestServerWithPool(t, newTOCMock(nil), func(pool *pgxpool.Pool, deps *api.Deps) {
				cfg := pool.Config()
				cfg.ConnConfig.Tracer = trace
				booksPool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(booksPool.Close)
				deps.Books = service.NewBookService(booksPool, deps.Storage, deps.Log)
			})
			base := server.URL + "/api/v1"
			user, name, pass := seedUser(t, pool)
			_, peerName, peerPass := seedUser(t, pool)
			token, peer := login(t, base, name, pass), login(t, base, peerName, peerPass)
			source := seedSource(t, pool, user, "https://fixture.invalid/wave16-meta", "{}")
			_, book := createBook(t, base, token, "wave16 original", source, "https://fixture.invalid/wave16-book")
			_, other := createBook(t, base, token, "wave16 duplicate", source, "https://fixture.invalid/wave16-other")
			if book.ID == uuid.Nil || other.ID == uuid.Nil {
				t.Fatal("book fixtures missing")
			}
			execWave14(t, pool, `UPDATE books SET cover_url='https://fixture.invalid/default',
				custom_cover_url='https://fixture.invalid/custom', kind='fixture kind', word_count=123,
				total_chapters=7,latest_chapter_title='fixture latest',latest_chapter_at='2020-05-02T00:00:00Z',
				last_read_at='2020-05-01T00:00:00Z' WHERE id=$1 AND user_id=$2`, book.ID, user)
			endpoint := base + "/books/" + book.ID.String()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			get := func() api.Book {
				t.Helper()
				result := wave16HTTP(ctx, http.MethodGet, endpoint, token, nil)
				if result.err != nil || result.status != 200 {
					t.Fatalf("read current book status=%d error=%v", result.status, result.err)
				}
				return decodeWave14[api.Book](t, result.body)
			}
			read := func() (int, string, uint32) {
				t.Helper()
				var ver int
				var name string
				var pid uint32
				if err := pool.QueryRow(ctx, "SELECT version,name,pg_backend_pid() FROM books WHERE user_id=$1 AND id=$2", user, book.ID).Scan(&ver, &name, &pid); err != nil {
					t.Fatal(err)
				}
				return ver, name, pid
			}
			payload := func(ver int, title string) []byte {
				t.Helper()
				return mustJSON(t, map[string]any{"version": ver, "name": title, "intro": title, "status": "completed", "custom_cover_url": ""})
			}
			initial := get()
			for _, control := range []struct {
				token   string
				version int
				name    string
				status  int
			}{
				{token, initial.Version - 1, "stale", 409},
				{peer, initial.Version, "foreign", 404},
				{token, initial.Version, "wave16 duplicate", 409},
			} {
				resp := wave16HTTP(ctx, http.MethodPatch, endpoint, control.token, payload(control.version, control.name))
				if resp.err != nil || resp.status != control.status || get().Version != initial.Version {
					t.Fatalf("failed update changed version or public status: got=%d want=%d err=%v", resp.status, control.status, resp.err)
				}
			}
			canceled, stop := context.WithCancel(ctx)
			stop()
			nameAfterCancel := "canceled"
			_, err := service.NewBookService(pool, nil, nil).Update(canceled, user, book.ID,
				repository.BookPatch{Name: &nameAfterCancel}, int64(initial.Version))
			if !errors.Is(err, context.Canceled) || get().Version != initial.Version {
				t.Fatalf("canceled update changed version or error: %v", err)
			}
			t.Log("stale, foreign, duplicate, and pre-canceled writes left the version intact")

			var once sync.Once
			release := func() { once.Do(func() { close(trace.proceed) }) }
			defer release()
			results := make(chan wave16Response, 1)
			trace.armed.Store(true)
			input := payload(initial.Version, "wave16 A")
			go func() { results <- wave16HTTP(ctx, http.MethodPatch, endpoint, token, input) }()
			var aPID uint32
			select {
			case aPID = <-trace.ready:
			case result := <-results:
				t.Fatalf("A returned before the traced update: %+v", result)
			case <-ctx.Done():
				t.Fatal("write phase never arrived")
			}
			versionA, nameA, readPID := read()
			viewA := get()
			viewA.Progress = nil // PATCH projects the written book; GET also projects reading progress.
			if nameA != "wave16 A" || versionA != initial.Version+1 || viewA.Version != versionA || aPID == readPID ||
				viewA.CustomCoverUrl != nil || viewA.CoverUrl == nil || *viewA.CoverUrl != "https://fixture.invalid/default" ||
				viewA.ActiveSourceId == nil || *viewA.ActiveSourceId != source || viewA.WordCount == nil || *viewA.WordCount != 123 {
				t.Fatalf("independent connection did not observe A's committed full row: A=%d reader=%d name=%s version=%d", aPID, readPID, nameA, versionA)
			}
			t.Logf("A committed on PG pid=%d before HTTP return; independent pid=%d observed %q version=%d", aPID, readPID, nameA, versionA)
			switch action {
			case "edit":
				res := wave16HTTP(ctx, http.MethodPatch, endpoint, token, payload(versionA, "wave16 B"))
				v, n, _ := read()
				if res.err != nil || res.status != 200 || n != "wave16 B" || v != versionA+1 {
					t.Fatalf("B did not commit: status=%d version=%d name=%s error=%v", res.status, v, n, res.err)
				}
				if b := decodeWave14[api.Book](t, res.body); b.Name != n || b.Version != v {
					t.Fatalf("B response diverged from its committed row")
				}
				t.Logf("B HTTP PATCH committed %q version=%d while A response was held", n, v)
			case "delete":
				res := wave16HTTP(ctx, http.MethodDelete, endpoint, token, nil)
				n := dbInt(t, pool, "SELECT count(*) FROM books WHERE user_id=$1 AND id=$2", user, book.ID)
				if res.err != nil || res.status != 204 || n != 0 {
					t.Fatalf("B did not delete committed A: status=%d rows=%d error=%v", res.status, n, res.err)
				}
				t.Log("B HTTP DELETE committed while A response was held; independent read found zero rows")
			}
			release()
			select {
			case res := <-results:
				if res.err != nil || res.status != 200 {
					t.Fatalf("A's already committed write returned status=%d error=%v", res.status, res.err)
				}
				returned := decodeWave14[api.Book](t, res.body)
				t.Logf("A HTTP response name=%q version=%d; own write version=%d", returned.Name, returned.Version, viewA.Version)
				if !bytes.Equal(mustJSON(t, returned), mustJSON(t, viewA)) {
					t.Errorf("A's response differs from the full row observed after its own commit")
				}
			case <-ctx.Done():
				t.Fatal("A did not return after releasing the phase")
			}
		})
	}
}

func TestWave16BookshelfStablePages(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, pass := seedUser(t, pool)
	peer, _, _ := seedUser(t, pool)
	token := login(t, base, name, pass)
	source := seedSource(t, pool, user, "https://fixture.invalid/paging", "{}")
	fixtureID := func(n int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("19caec11-afa3-40a8-9487-00000000%04d", n)) }
	for _, n := range []int{3, 8, 2, 10, 1, 7, 9, 4, 6, 5, 11, 12} {
		lastRead := ""
		created := "2020-07-01T00:00:00Z"
		if n == 11 || n == 12 {
			lastRead = "2021-07-01T00:00:00Z"
		}
		if n == 12 || n == 9 {
			created = "2020-08-01T00:00:00Z"
		}
		kind, status := "online", "unknown"
		var active, bookURL any
		switch n % 3 {
		case 0:
			kind = "local"
		case 1:
			active, bookURL = source, "https://fixture.invalid/paging/book"
		}
		if n%2 == 0 {
			status = "completed"
		}
		execWave14(t, pool, `INSERT INTO books(id,user_id,name,book_type,status,created_at,last_read_at,cover_url,custom_cover_url,active_source_id,active_book_url)
			VALUES($1,$2,$3,$4,$5,$6::text::timestamptz,nullif($7::text,'')::timestamptz,'https://fixture.invalid/default',$8,$9,$10)`,
			fixtureID(n), user, fmt.Sprintf("wave16 page %02d", n), kind, status, created, lastRead,
			map[bool]any{true: "https://fixture.invalid/custom", false: nil}[n%2 == 0], active, bookURL)
	}
	execWave14(t, pool, `INSERT INTO books(id,user_id,name,created_at,last_read_at) VALUES($1,$2,'wave16 page peer','2020-08-01','2022-01-01')`, fixtureID(13), peer)
	expected := func(filter string) []uuid.UUID {
		t.Helper()
		rows, err := pool.Query(t.Context(), `SELECT id FROM books WHERE user_id=$1 `+filter+
			` ORDER BY last_read_at DESC NULLS LAST,created_at DESC,id DESC`, user)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		ids := []uuid.UUID{}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	list := func(query string) api.BookPage {
		t.Helper()
		status, body := doJSON(t, http.MethodGet, base+"/books"+query, token, nil)
		if status != 200 {
			t.Fatalf("bookshelf HTTP=%d, query=%s", status, query)
		}
		return decodeWave14[api.BookPage](t, body)
	}
	verify := func(page api.BookPage, want []uuid.UUID, n, limit, total int) {
		t.Helper()
		ids := []uuid.UUID{}
		for _, book := range page.Items {
			ids = append(ids, book.Id)
			wantURL := "https://fixture.invalid/default"
			if book.Status == "completed" {
				wantURL = "https://fixture.invalid/custom"
			}
			if book.CoverUrl == nil || *book.CoverUrl != wantURL || book.Id == fixtureID(13) {
				t.Errorf("cover projection or tenant filter changed")
			}
		}
		t.Logf("page=%d limit=%d total=%d exact IDs actual=%v expected=%v", n, limit, total, ids, want)
		if page.Page != n || page.PageSize != limit || page.Total != total || page.TotalPages == nil ||
			*page.TotalPages != (total+limit-1)/limit || !slices.Equal(ids, want) {
			t.Errorf("page metadata or exact ID order mismatch")
		}
	}
	all := expected("")
	for _, group := range []struct {
		query, sql string
		limit      int
	}{
		{"", "", 2}, {"", "", 5},
		{"&status=completed", "AND status='completed'", 2},
		{"&needs_source=true", "AND book_type='online' AND active_source_id IS NULL", 2},
		{"&needs_source=false", "AND (book_type<>'online' OR active_source_id IS NOT NULL)", 3},
		{"&q=missing", "AND name ILIKE '%missing%'", 2},
	} {
		want := expected(group.sql)
		for n, from := 1, 0; from < len(want) || n == 1; n, from = n+1, from+group.limit {
			verify(list(fmt.Sprintf("?page=%d&page_size=%d%s", n, group.limit, group.query)),
				want[from:min(from+group.limit, len(want))], n, group.limit, len(want))
		}
	}
	verify(list(""), all, 1, 20, len(all))
	verify(list("?page=1&page_size=101"), all, 1, 100, len(all))
	verify(list("?page=9&page_size=2"), nil, 9, 2, len(all))
	verify(list(fmt.Sprintf("?page=%d&page_size=2", math.MaxInt)), nil, math.MaxInt, 2, len(all))
}
