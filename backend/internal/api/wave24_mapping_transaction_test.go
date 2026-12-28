//go:build integration

package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/service"
)

const wave24BookLock = "SELECT id FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE"

type wave24Query struct {
	pid  uint32
	sql  string
	args []any
	tx   byte
}

type wave24Trace struct {
	before func(context.Context, wave24Query)
	after  func(context.Context, wave24Query, error)
}

type wave24TraceKey struct{}

func (tr *wave24Trace) TraceQueryStart(ctx context.Context, c *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	q := wave24Query{c.PgConn().PID(), strings.Join(strings.Fields(data.SQL), " "), data.Args, c.PgConn().TxStatus()}
	if tr.before != nil {
		tr.before(ctx, q)
	}
	return context.WithValue(ctx, wave24TraceKey{}, q)
}

func (tr *wave24Trace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if tr.after != nil {
		tr.after(ctx, ctx.Value(wave24TraceKey{}).(wave24Query), data.Err)
	}
}

func (q wave24Query) bookLock(book uuid.UUID) bool {
	return q.sql == wave24BookLock && len(q.args) == 2 && q.args[1] == book
}

func (q wave24Query) deleteMapping(mapping uuid.UUID) bool {
	return strings.HasPrefix(q.sql, "DELETE FROM book_source_mappings m") && len(q.args) == 3 && q.args[2] == mapping
}

type wave24HTTP struct {
	status int
	body   []byte
	err    error
}

type wave24Server struct {
	server      *httptest.Server
	db          *pgxpool.Pool
	base, token string
	user        uuid.UUID
}

func newWave24Server(t *testing.T, fetch service.Fetcher, tr *wave24Trace) wave24Server {
	t.Helper()
	ts, db := newTestServerWithPool(t, fetch, func(pool *pgxpool.Pool, deps *api.Deps) {
		if tr == nil {
			return
		}
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = tr
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		deps.Mapping = service.NewMappingService(traced)
	})
	base := ts.URL + "/api/v1"
	user, name, pass := seedUser(t, db)
	return wave24Server{ts, db, base, login(t, base, name, pass), user}
}

func (s wave24Server) request(ctx context.Context, method, path string, body []byte) wave24HTTP {
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, strings.NewReader(string(body)))
	if err != nil {
		return wave24HTTP{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.server.Client().Do(req)
	if err != nil {
		return wave24HTTP{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return wave24HTTP{resp.StatusCode, raw, err}
}

func wave24Start(ctx context.Context, s wave24Server, method, path string, body []byte) <-chan wave24HTTP {
	out := make(chan wave24HTTP, 1)
	go func() { out <- s.request(ctx, method, path, body) }()
	return out
}

func wave24Receive[T any](t *testing.T, ctx context.Context, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", what, ctx.Err())
	}
	var zero T
	return zero
}

func wave24Barrier() (<-chan struct{}, func()) {
	ch := make(chan struct{})
	release := sync.OnceFunc(func() { close(ch) })
	return ch, release
}

func wave24Hold(ctx context.Context, until <-chan struct{}) {
	select {
	case <-until:
	case <-ctx.Done():
	}
}

func wave24AssertHTTP(t *testing.T, r wave24HTTP, status int, code string) {
	t.Helper()
	if r.err != nil || r.status != status {
		t.Errorf("HTTP=%d err=%v body=%s want=%d", r.status, r.err, r.body, status)
		return
	}
	if code != "" && wave15ErrorCode(t, r.body) != code {
		t.Errorf("HTTP code body=%s want=%s", r.body, code)
	}
}

func wave24Waiting(t *testing.T, ctx context.Context, db *pgxpool.Pool, waiter, holder wave24Query) {
	t.Helper()
	if waiter.pid == holder.pid {
		t.Fatal("expected independent PostgreSQL connections")
	}
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		var kind, event string
		var blockers []int32
		err := db.QueryRow(ctx, "SELECT $2::int=ANY(pg_blocking_pids(pid)),coalesce(wait_event_type,''),coalesce(wait_event,''),pg_blocking_pids(pid) FROM pg_stat_activity WHERE pid=$1", waiter.pid, holder.pid).Scan(&blocked, &kind, &event, &blockers)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		if blocked && kind == "Lock" {
			t.Logf("PG wait waiter=%d blocker=%d blockers=%v type=%s event=%s waiter_tx=%c holder_tx=%c waiting_sql=%q", waiter.pid, holder.pid, blockers, kind, event, waiter.tx, holder.tx, waiter.sql)
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("missing real lock wait waiter=%d blocker=%d: %v", waiter.pid, holder.pid, ctx.Err())
		}
	}
}

func (s wave24Server) add(t *testing.T, book, src uuid.UUID, url string) uuid.UUID {
	t.Helper()
	r := s.request(t.Context(), http.MethodPost, wave24BookPath(book)+"/mappings", mustJSON(t, map[string]any{"source_id": src, "book_url": url}))
	if r.err != nil || r.status != 201 {
		t.Fatalf("add HTTP=%d err=%v body=%s", r.status, r.err, r.body)
	}
	return decodeWave14[api.BookSourceMapping](t, r.body).Id
}

func wave24BookPath(id uuid.UUID) string { return "/books/" + id.String() }

func wave24MapPath(book, mapping uuid.UUID) string {
	return wave24BookPath(book) + "/mappings/" + mapping.String()
}

func wave24SwitchBody(t *testing.T, source uuid.UUID, url string) []byte {
	data := map[string]any{"source_id": source}
	if url != "" {
		data["book_url"] = url
	}
	return mustJSON(t, data)
}

func wave24SeedSwitch(t *testing.T, s wave24Server) (msBook, uuid.UUID, string) {
	t.Helper()
	book := seedMultiSourceBook(t, s.db, s.base, s.token, s.user, "Wave24 switch", 3, 3)
	mapping := uuid.MustParse(dbString(t, s.db, "SELECT id::text FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", book.BookID, book.OtherSource))
	url := dbString(t, s.db, "SELECT book_url FROM book_source_mappings WHERE id=$1", mapping)
	execWave14(t, s.db, "INSERT INTO reading_progress(user_id,book_id,chapter_index,chapter_title,normalized_title,char_offset,chapter_ratio,client_updated_at,version) VALUES($1,$2,0,'第1章','n:1',17,0.25,'2026-01-02T00:00:00Z',4)", s.user, book.BookID)
	return book, mapping, url
}

func wave24Active(t *testing.T, s wave24Server, book, src uuid.UUID, url string, target uuid.UUID) {
	t.Helper()
	got := dbString(t, s.db, "SELECT concat_ws('|',b.user_id,b.id,b.active_source_id,b.active_book_url,(SELECT count(*) FROM book_source_mappings m WHERE m.book_id=b.id AND m.sync_status='active'),coalesce((SELECT id::text FROM book_source_mappings m WHERE m.book_id=b.id AND m.source_id=b.active_source_id AND m.book_url=b.active_book_url AND m.sync_status='active'),'')) FROM books b WHERE b.id=$1", book)
	prefix := fmt.Sprintf("%s|%s|%s|%s|1|", s.user, book, src, url)
	t.Logf("SQL active user/book/source/URL/count/mapping=%s", got)
	if !strings.HasPrefix(got, prefix) {
		t.Errorf("book active mapping invariant: %s want %s", got, prefix)
		return
	}
	id, err := uuid.Parse(strings.TrimPrefix(got, prefix))
	if err != nil || (target != uuid.Nil && id != target) {
		t.Errorf("active mapping id=%s err=%v want=%s", id, err, target)
	}
}

func TestWave24CF0009SwitchFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	switchGate, releaseSwitch := wave24Barrier()
	defer releaseSwitch()
	deleteGate, releaseDelete := wave24Barrier()
	defer releaseDelete()
	switchLocked, deleteLock, deleteWrite := make(chan wave24Query, 1), make(chan wave24Query, 1), make(chan wave24Query, 1)
	var route atomic.Bool
	var bookID, mappingID uuid.UUID
	tr := &wave24Trace{
		before: func(ctx context.Context, q wave24Query) {
			if !route.Load() {
				return
			}
			if q.bookLock(bookID) {
				deleteLock <- q
			}
			if q.deleteMapping(mappingID) {
				deleteWrite <- q
				wave24Hold(ctx, deleteGate)
			}
		},
		after: func(ctx context.Context, q wave24Query, err error) {
			if !route.Load() && err == nil && q.bookLock(bookID) {
				switchLocked <- q
				wave24Hold(ctx, switchGate)
			}
		},
	}
	mock := newTOCMock(nil)
	s := newWave24Server(t, mock, tr)
	book, mapping, url := wave24SeedSwitch(t, s)
	bookID, mappingID = book.BookID, mapping
	t.Logf("isolation=%s mapping=%s original_status=%s", dbString(t, s.db, "SHOW transaction_isolation"), mapping, dbString(t, s.db, "SELECT sync_status::text FROM book_source_mappings WHERE id=$1", mapping))
	switching := wave24Start(ctx, s, http.MethodPost, wave24BookPath(bookID)+"/switch-source", wave24SwitchBody(t, book.OtherSource, ""))
	holder := wave24Receive(t, ctx, switchLocked, "Switch book lock")
	if holder.tx != 'T' {
		t.Fatalf("Switch book lock tx=%c", holder.tx)
	}
	route.Store(true)
	deleting := wave24Start(ctx, s, http.MethodDelete, wave24MapPath(bookID, mapping), nil)
	select {
	case waiter := <-deleteLock:
		if waiter.tx != 'T' {
			t.Fatalf("Delete book lock tx=%c", waiter.tx)
		}
		wave24Waiting(t, ctx, s.db, waiter, holder)
	case write := <-deleteWrite:
		if write.pid == holder.pid {
			t.Fatal("stale DELETE must use another connection")
		}
		t.Logf("Delete passed its standby validation to mapping DELETE before Switch commit pid=%d tx=%c SQL=%q", write.pid, write.tx, write.sql)
	case <-ctx.Done():
		t.Fatal("Delete reached neither the book lock nor the mapping statement")
	}
	releaseSwitch()
	sw := wave24Receive(t, ctx, switching, "Switch commit")
	wave24AssertHTTP(t, sw, 200, "")
	wave24Active(t, s, bookID, book.OtherSource, url, mapping)
	afterSwitch := wave22BookState(t, s.db, bookID)
	releaseDelete()
	del := wave24Receive(t, ctx, deleting, "Delete response")
	t.Logf("Switch first HTTP=%d followed by Delete HTTP=%d mock_fetches=%d", sw.status, del.status, mock.Count())
	wave24AssertHTTP(t, del, 409, "conflict")
	wave24Active(t, s, bookID, book.OtherSource, url, mapping)
	if afterSwitch != wave22BookState(t, s.db, bookID) || mock.Count() != 0 {
		t.Error("Delete changed Switch's committed state or fetched a source")
	}
}

func TestWave24CF0009DeleteFirst(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit_url_%t", explicit), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			gate, release := wave24Barrier()
			defer release()
			reached, switchLock := make(chan wave24Query, 1), make(chan wave24Query, 1)
			var bookID, mappingID uuid.UUID
			var switching atomic.Bool
			tr := &wave24Trace{before: func(ctx context.Context, q wave24Query) {
				if q.deleteMapping(mappingID) {
					reached <- q
					wave24Hold(ctx, gate)
				}
				if switching.Load() && q.bookLock(bookID) {
					switchLock <- q
				}
			}}
			mock := newTOCMock(nil)
			s := newWave24Server(t, mock, tr)
			book, mapping, url := wave24SeedSwitch(t, s)
			bookID, mappingID = book.BookID, mapping
			switchURL := ""
			if explicit {
				s.add(t, bookID, book.OtherSource, "http://mock-ms2.example/second")
				switchURL = url
			}
			oldURL := dbString(t, s.db, "SELECT active_book_url FROM books WHERE id=$1", bookID)
			oldMapping := uuid.MustParse(dbString(t, s.db, "SELECT id::text FROM book_source_mappings WHERE book_id=$1 AND sync_status='active'", bookID))
			oldProgress := dbString(t, s.db, "SELECT to_jsonb(p)::text FROM reading_progress p WHERE book_id=$1 AND user_id=$2", bookID, s.user)

			deleting := wave24Start(ctx, s, http.MethodDelete, wave24MapPath(bookID, mapping), nil)
			holder := wave24Receive(t, ctx, reached, "Delete mapping write")
			if holder.tx != 'T' {
				t.Fatalf("mapping delete tx=%c", holder.tx)
			}
			switching.Store(true)
			sw := wave24Start(ctx, s, http.MethodPost, wave24BookPath(bookID)+"/switch-source", wave24SwitchBody(t, book.OtherSource, switchURL))
			waiter := wave24Receive(t, ctx, switchLock, "Switch lock attempt")
			wave24Waiting(t, ctx, s.db, waiter, holder)
			release()
			d := wave24Receive(t, ctx, deleting, "Delete commit")
			r := wave24Receive(t, ctx, sw, "Switch after Delete")
			t.Logf("Delete first HTTP=%d followed by Switch HTTP=%d explicit=%t", d.status, r.status, explicit)
			wave24AssertHTTP(t, d, 204, "")
			if explicit {
				wave24AssertHTTP(t, r, 422, "relocation_failed")
				wave24Active(t, s, bookID, book.ActiveSource, oldURL, oldMapping)
				if got := dbString(t, s.db, "SELECT to_jsonb(p)::text FROM reading_progress p WHERE book_id=$1 AND user_id=$2", bookID, s.user); got != oldProgress {
					t.Error("rejected switch changed progress")
				}
				if mock.Count() != 0 {
					t.Errorf("unexpected fetches %d", mock.Count())
				}
			} else {
				wave24AssertHTTP(t, r, 400, "validation_error")
				wave24Active(t, s, bookID, book.ActiveSource, oldURL, uuid.Nil)
			}
			if dbInt(t, s.db, "SELECT count(*) FROM book_source_mappings WHERE id=$1", mapping) != 0 {
				t.Error("deleted mapping ID survived")
			}
			wave24AssertHTTP(t, s.request(ctx, http.MethodDelete, wave24MapPath(bookID, mapping), nil), 404, "not_found")
		})
	}
}

func wave24Cancel(t *testing.T, ctx context.Context, db *pgxpool.Pool, q wave24Query) {
	t.Helper()
	var canceled bool
	if err := db.QueryRow(ctx, "SELECT pg_cancel_backend($1::int)", q.pid).Scan(&canceled); err != nil || !canceled {
		t.Fatalf("cancel isolated PID=%d: canceled=%t err=%v", q.pid, canceled, err)
	}
}

func wave24SQLState(err error) string {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		return pgerr.Code
	}
	return ""
}

func TestWave24CF0009CancelMappingDelete(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	start, end := make(chan wave24Query, 2), make(chan string, 2)
	var mappingID uuid.UUID
	tr := &wave24Trace{
		before: func(_ context.Context, q wave24Query) {
			if q.deleteMapping(mappingID) {
				start <- q
			}
		},
		after: func(_ context.Context, q wave24Query, err error) {
			if q.deleteMapping(mappingID) {
				end <- wave24SQLState(err)
			}
		},
	}
	s := newWave24Server(t, newTOCMock(nil), tr)
	book, mapping, _ := wave24SeedSwitch(t, s)
	mappingID = mapping
	before := wave22BookState(t, s.db, book.BookID)
	lock, err := s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(context.Background())
	var pid uint32
	if err = lock.QueryRow(ctx, "SELECT pg_backend_pid() FROM book_source_mappings WHERE id=$1 FOR UPDATE", mapping).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	deleting := wave24Start(ctx, s, http.MethodDelete, wave24MapPath(book.BookID, mapping), nil)
	q := wave24Receive(t, ctx, start, "Delete mapping attempt")
	wave24Waiting(t, ctx, s.db, q, wave24Query{pid: pid, tx: 'T'})
	wave24Cancel(t, ctx, s.db, q)
	wave24AssertHTTP(t, wave24Receive(t, ctx, deleting, "canceled DELETE HTTP"), 500, "internal_error")
	state := wave24Receive(t, ctx, end, "canceled mapping SQLSTATE")
	t.Logf("injected PostgreSQL statement cancellation SQLSTATE=%s SQL_unchanged=%t", state, before == wave22BookState(t, s.db, book.BookID))
	if state != "57014" || before != wave22BookState(t, s.db, book.BookID) {
		t.Error("cancellation did not retain exact mapping and book state")
	}
	if err = lock.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	wave24AssertHTTP(t, s.request(ctx, http.MethodDelete, wave24MapPath(book.BookID, mapping), nil), 204, "")
}

const (
	wave24A    = "https://wave24-a.invalid/book"
	wave24B    = "https://wave24-b.invalid/book"
	wave24Peer = "https://wave24-b.invalid/peer"
)

func wave24DirectoryMock() *tocMock {
	return newTOCMock(map[string]string{
		wave24A:    tocPage(false, []string{"/active/1", "/active/2"}, ""),
		wave24B:    tocPage(false, []string{"/standby/1", "/standby/2"}, ""),
		wave24Peer: tocPage(false, []string{"/other/1", "/other/2"}, ""),
	})
}

func wave24MakeBook(t *testing.T, s wave24Server, name string, src uuid.UUID, url string) uuid.UUID {
	t.Helper()
	status, book := createBook(t, s.base, s.token, name, src, url)
	if status != 201 {
		t.Fatalf("seed book %q HTTP=%d", name, status)
	}
	return book.ID
}

func wave24LoadTOC(t *testing.T, s wave24Server, book, source uuid.UUID) {
	t.Helper()
	status, out := getChapters(t, s.base, s.token, book.String(), "?source_id="+source.String())
	if status != 200 || out.Total != 2 || len(out.Items) != 2 || out.SourceID != source {
		t.Fatalf("HTTP preview=%d result=%+v", status, out)
	}
	if dbInt(t, s.db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index IS NOT NULL", book, source) != 2 {
		t.Fatal("preview did not persist its directory")
	}
}

func wave24Directories(t *testing.T, s wave24Server, tag string) (book, a, b, mapping uuid.UUID) {
	t.Helper()
	rules := tocRulesJSON("ul.list li", "a@text", "a@href", "", "")
	a = seedSource(t, s.db, s.user, "https://wave24-a.invalid", rules)
	b = seedSource(t, s.db, s.user, "https://wave24-b.invalid", rules)
	book = wave24MakeBook(t, s, tag, a, wave24A)
	mapping = s.add(t, book, b, wave24B)
	wave24LoadTOC(t, s, book, a)
	wave24LoadTOC(t, s, book, b)
	return
}

func wave24Chapters(t *testing.T, db *pgxpool.Pool, book, source uuid.UUID) string {
	t.Helper()
	return dbString(t, db, "SELECT coalesce(jsonb_agg(to_jsonb(c) ORDER BY c.chapter_index,c.id),'[]')::text FROM chapters c WHERE book_id=$1 AND source_id=$2", book, source)
}

func TestWave24CF0225DirectoryLifecycle(t *testing.T) {
	mock := wave24DirectoryMock()
	s := newWave24Server(t, mock, nil)
	book, a, b, mapping := wave24Directories(t, s, "Owner book")
	other := wave24MakeBook(t, s, "Same source, other book", b, wave24Peer)
	wave24LoadTOC(t, s, other, b)
	peerUser, name, pass := seedUser(t, s.db)
	peer := s
	peer.user, peer.token = peerUser, login(t, s.base, name, pass)
	peerSource := seedSource(t, s.db, peerUser, "https://wave24-b.invalid", tocRulesJSON("ul.list li", "a@text", "a@href", "", ""))
	peerBook := wave24MakeBook(t, peer, "Unrelated tenant", peerSource, wave24Peer)
	wave24LoadTOC(t, peer, peerBook, peerSource)
	otherSource := seedSource(t, s.db, s.user, "https://wave24-c.invalid", tocRulesJSON("ul.list li", "a@text", "a@href", "", ""))
	s.add(t, book, otherSource, wave24Peer)
	wave24LoadTOC(t, s, book, otherSource)
	execWave14(t, s.db, "INSERT INTO reading_progress(user_id,book_id,chapter_index,chapter_title,normalized_title,char_offset,version) VALUES($1,$2,0,'kept','kept',4,5)", s.user, book)
	execWave14(t, s.db, "INSERT INTO chapter_source_overrides(user_id,book_id,chapter_index,source_id,chapter_url,chapter_title,normalized_title,status) VALUES($1,$2,0,$3,'https://wave24-b.invalid/standby/1','kept','kept','active')", s.user, book, b)
	related := func() string {
		return dbString(t, s.db, "SELECT jsonb_build_array(to_jsonb(b),(SELECT jsonb_agg(to_jsonb(p)) FROM reading_progress p WHERE p.book_id=b.id),(SELECT jsonb_agg(to_jsonb(o)) FROM chapter_source_overrides o WHERE o.book_id=b.id))::text FROM books b WHERE id=$1", book)
	}
	kept, active, otherDir, peerState, otherSourceDir := related(), wave24Chapters(t, s.db, book, a), wave24Chapters(t, s.db, other, b), wave22BookState(t, s.db, peerBook), wave24Chapters(t, s.db, book, otherSource)
	initial := wave24Chapters(t, s.db, book, b)
	if initial == "[]" {
		t.Fatal("initial directory missing")
	}
	before := wave22BookState(t, s.db, book)
	wave24AssertHTTP(t, peer.request(t.Context(), http.MethodDelete, wave24MapPath(book, mapping), nil), 404, "not_found")
	activeMapping := uuid.MustParse(dbString(t, s.db, "SELECT id::text FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", book, a))
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, wave24MapPath(book, activeMapping), nil), 409, "conflict")
	if before != wave22BookState(t, s.db, book) {
		t.Error("foreign or active mapping rejection changed state")
	}
	sibling := s.add(t, book, b, "https://wave24-b.invalid/another-url")
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, wave24MapPath(book, mapping), nil), 204, "")
	cleared := wave24Chapters(t, s.db, book, b) == "[]"
	t.Logf("same source other URL after owner delete chapters_cleared=%t", cleared)
	if !cleared || dbInt(t, s.db, "SELECT count(*) FROM book_source_mappings WHERE id=$1 AND book_id=$2 AND source_id=$3 AND book_url='https://wave24-b.invalid/another-url'", sibling, book, b) != 1 {
		t.Error("owner deletion retained wrong directory or removed other URL mapping")
	}
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, wave24MapPath(book, sibling), nil), 204, "")
	remaining := dbInt(t, s.db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book, b)
	t.Logf("last same-source standby deletion HTTP=204 persisted_chapters=%d", remaining)
	if remaining != 0 || dbInt(t, s.db, "SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", book, b) != 0 {
		t.Error("last standby deletion left orphan chapters or mapping")
	}
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, wave24MapPath(book, sibling), nil), 404, "not_found")
	emptySource := seedSource(t, s.db, s.user, "https://wave24-empty.invalid", "{}")
	empty := s.add(t, book, emptySource, "https://wave24-empty.invalid/book")
	wave24AssertHTTP(t, s.request(t.Context(), http.MethodDelete, wave24MapPath(book, empty), nil), 204, "")
	if active != wave24Chapters(t, s.db, book, a) || otherDir != wave24Chapters(t, s.db, other, b) || peerState != wave22BookState(t, s.db, peerBook) || otherSourceDir != wave24Chapters(t, s.db, book, otherSource) || kept != related() {
		t.Error("scope deletion changed active, unrelated or protected rows")
	}
	t.Logf("fk_to_chapters=%d source_fetches=%d", dbInt(t, s.db, "SELECT count(*) FROM pg_constraint WHERE contype='f' AND confrelid='chapters'::regclass"), mock.Count())
	if mock.Count() != 5 {
		t.Errorf("fixture expected exactly five real preview fetches, got %d", mock.Count())
	}
}

func TestWave24CF0225CancelCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	start, done := make(chan wave24Query, 2), make(chan string, 2)
	mapDone := make(chan wave24Query, 2)
	tr := &wave24Trace{
		before: func(_ context.Context, q wave24Query) {
			if strings.HasPrefix(q.sql, "DELETE FROM chapters") {
				start <- q
			}
		},
		after: func(_ context.Context, q wave24Query, err error) {
			if strings.HasPrefix(q.sql, "DELETE FROM book_source_mappings") && err == nil {
				mapDone <- q
			}
			if strings.HasPrefix(q.sql, "DELETE FROM chapters") {
				done <- wave24SQLState(err)
			}
		},
	}
	s := newWave24Server(t, wave24DirectoryMock(), tr)
	book, _, src, mapping := wave24Directories(t, s, "Cancel cleanup")
	before := wave22BookState(t, s.db, book)
	blocker, err := s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	var pid uint32
	if err = blocker.QueryRow(ctx, "SELECT pg_backend_pid() FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index=0 FOR UPDATE", book, src).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	httpDone := wave24Start(ctx, s, http.MethodDelete, wave24MapPath(book, mapping), nil)
	var q wave24Query
	select {
	case q = <-start:
	case r := <-httpDone:
		t.Fatalf("HTTP=%d completed with no chapter cleanup statement; remaining chapters=%d", r.status, dbInt(t, s.db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book, src))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	m := wave24Receive(t, ctx, mapDone, "mapping delete on transaction")
	if m.pid != q.pid || m.tx != 'T' || q.tx != 'T' {
		t.Fatalf("different transaction contexts mapping=%+v chapters=%+v", m, q)
	}
	wave24Waiting(t, ctx, s.db, q, wave24Query{pid: pid, tx: 'T'})
	if visible := dbInt(t, s.db, "SELECT count(*) FROM book_source_mappings WHERE id=$1", mapping); visible != 1 {
		t.Errorf("uncommitted Delete visible outside tx: %d", visible)
	}
	wave24Cancel(t, ctx, s.db, q)
	wave24AssertHTTP(t, wave24Receive(t, ctx, httpDone, "canceled chapter cleanup HTTP"), 500, "internal_error")
	state := wave24Receive(t, ctx, done, "chapter cleanup SQLSTATE")
	unchanged := before == wave22BookState(t, s.db, book)
	t.Logf("same PID %d mapping/chapter DELETE rolled back SQLSTATE=%s entire_book_unchanged=%t", q.pid, state, unchanged)
	if state != "57014" || !unchanged {
		t.Error("partial DELETE survived chapter cancellation")
	}
	if err = blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	wave24AssertHTTP(t, s.request(ctx, http.MethodDelete, wave24MapPath(book, mapping), nil), 204, "")
	if got := dbInt(t, s.db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book, src); got != 0 {
		t.Errorf("retry leaves %d chapters", got)
	}
}

type wave24GatedFetcher struct {
	delegate service.Fetcher
	armed    atomic.Bool
	reached  chan string
	release  <-chan struct{}
}

func (f *wave24GatedFetcher) Get(ctx context.Context, url string, h http.Header) (*fetcher.Response, error) {
	if url == wave24B && f.armed.CompareAndSwap(true, false) {
		f.reached <- url
		wave24Hold(ctx, f.release)
	}
	return f.delegate.Get(ctx, url, h)
}

func TestWave24CF0225PendingRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	gate, release := wave24Barrier()
	defer release()
	mock := wave24DirectoryMock()
	ft := &wave24GatedFetcher{delegate: mock, reached: make(chan string, 1), release: gate}
	s := newWave24Server(t, ft, nil)
	book, active, standby, mapping := wave24Directories(t, s, "Pending refresh")
	activeBefore := wave24Chapters(t, s.db, book, active)
	ft.armed.Store(true)
	refresh := wave24Start(ctx, s, http.MethodGet, wave24BookPath(book)+"/chapters?refresh=true&source_id="+standby.String(), nil)
	t.Logf("pending refresh selected URL %q before deletion", wave24Receive(t, ctx, ft.reached, "pending TOC fetch"))
	wave24AssertHTTP(t, s.request(ctx, http.MethodDelete, wave24MapPath(book, mapping), nil), 204, "")
	release()
	r := wave24Receive(t, ctx, refresh, "pending TOC response")
	wave24AssertHTTP(t, r, 422, "relocation_failed")
	residual := dbInt(t, s.db, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2", book, standby)
	t.Logf("refresh after deletion HTTP=%d residual_standby_rows=%d fetches=%d", r.status, residual, mock.Count())
	if residual != 0 || activeBefore != wave24Chapters(t, s.db, book, active) || mock.Count() != 3 {
		t.Error("in-flight refresh or deletion left invalid directory state")
	}
}
