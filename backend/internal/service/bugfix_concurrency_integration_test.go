//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

func TestBatch5YLB030SwitchAgainstDisable(t *testing.T) {
	f := relocationSeed(t, 4)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	tx, e := f.pool.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(context.Background())
	if _, e = tx.Exec(ctx, "UPDATE book_sources SET enabled=false WHERE id=$1", f.b); e != nil {
		t.Fatal(e)
	}
	events := make(chan string, 16)
	traced := consistencyPool(t, f.pool, &consistencyTracer{match: func(q string) bool {
		switch {
		case strings.Contains(q, "FROM book_sources WHERE user_id = $1 AND id = $2 FOR SHARE"):
			events <- "source"
		case strings.Contains(q, "SELECT id FROM books") && strings.Contains(q, "FOR UPDATE"):
			events <- "book"
		case strings.Contains(q, "UPDATE books SET active_source_id"):
			events <- "publish"
		}
		return false
	}})
	done := make(chan error, 1)
	go func() { _, e := NewMappingService(traced).Switch(ctx, f.user, f.book, f.b, nil, false); done <- e }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}()
	var first string
	select {
	case first = <-events:
	case <-ctx.Done():
		t.Fatal("switch did not reach actual lock")
	}
	if first == "book" {
		// Wait until the old implementation has read enabled=true and reached publication.
		for event := first; event != "publish"; {
			select {
			case event = <-events:
			case <-ctx.Done():
				t.Fatal("old switch did not reach publication")
			}
		}
	}
	if e = tx.Commit(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-done:
		done <- e
	case <-ctx.Done():
		t.Fatal("concurrent switch stuck")
	}
	b, be := repository.NewBookRepository().Get(ctx, f.pool, f.user, f.book)
	t.Logf("first lock=%s switch_error=%v active=%v", first, e, b.ActiveSourceID)
	if first != "source" || !errors.Is(e, repository.ErrInvalidArgument) || be != nil || b.ActiveSourceID == nil || *b.ActiveSourceID != f.a {
		t.Fatal("disabled source switch or bad lock order", e, be)
	}
}

func TestBatch5YLB030DeleteAndHTTPContracts(t *testing.T) {
	f := relocationSeed(t, 4)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	locked, release := make(chan struct{}), make(chan struct{})
	tr := &consistencyTracer{match: func(q string) bool {
		return strings.Contains(q, "SELECT id FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE")
	}, end: func() { close(locked); <-release }}
	p := consistencyPool(t, f.pool, tr)
	done := make(chan error, 1)
	go func() { _, e := NewMappingService(p).Switch(ctx, f.user, f.book, f.b, nil, true); done <- e }()
	select {
	case <-locked:
	case <-ctx.Done():
		close(release)
		t.Fatal("switch did not reach book lock")
	}
	d := NewSourceService(f.pool).Delete(ctx, f.user, f.b)
	close(release)
	select {
	case e := <-done:
		if e != nil {
			t.Error("switch preview", e)
		}
	case <-ctx.Done():
		t.Fatal("switch did not exit")
	}
	if !errors.Is(d, repository.ErrVersionConflict) {
		t.Errorf("delete of target must conflict while source lock is owned: %v", d)
	}
	s := NewMappingService(f.pool)
	unknown := uuid.New()
	if _, e := s.Switch(ctx, f.user, unknown, unknown, nil, false); !errors.Is(e, repository.ErrNotFound) {
		t.Error("missing book contract", e)
	}
	if _, e := s.Switch(ctx, f.user, f.book, unknown, nil, false); !errors.Is(e, repository.ErrInvalidArgument) {
		t.Error("missing source contract", e)
	}
}

func TestBatch5YLB031OverrideSwitchDuringFetch(t *testing.T) {
	f := relocationSeed(t, 4)
	ctx := t.Context()
	mem := cache.NewMemory()
	calls := 0
	ft := wave08Fetcher(func(_ context.Context, target string) (*fetcher.Response, error) {
		calls++
		if _, e := NewMappingService(f.pool).Switch(ctx, f.user, f.book, f.b, nil, false); e != nil {
			return nil, e
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<body>synthetic chapter</body>")}, nil
	})
	s := NewOverrideService(f.pool).WithContent(NewContentService(f.pool, ft, nil, mem, nil, nil))
	_, _, _, e := s.SetWithPreview(ctx, f.user, f.book, 0, "https://example.com/override", &f.a)
	var count int
	if q := f.pool.QueryRow(ctx, "SELECT count(*) FROM chapter_source_overrides WHERE book_id=$1", f.book).Scan(&count); q != nil {
		t.Fatal(q)
	}
	_, ce := mem.Get(ctx, fmt.Sprintf("%s:%s:%s:0", contentCachePrefix, f.book, f.a))
	t.Logf("fetches=%d override=%d cache_miss=%v outcome=%v", calls, count, errors.Is(ce, cache.ErrMiss), e)
	if !errors.Is(e, ErrRelocationFailed) || calls != 1 || count != 0 || !errors.Is(ce, cache.ErrMiss) {
		t.Fatal("stale preview published", e, count, ce)
	}
}

type batch5FaultRow struct{ e error }

func (r batch5FaultRow) Scan(...any) error { return r.e }

type batch5FaultPool struct {
	transactionPool
	table string
	fault error
}

func (p batch5FaultPool) QueryRow(ctx context.Context, q string, args ...any) pgx.Row {
	if strings.Contains(q, p.table) {
		return batch5FaultRow{p.fault}
	}
	return p.transactionPool.QueryRow(ctx, q, args...)
}
func TestBatch5YLB032ContentFaultBoundaries(t *testing.T) {
	for _, table := range []string{"FROM chapter_source_overrides", "FROM book_sources WHERE user_id"} {
		t.Run(table, func(t *testing.T) {
			f := relocationSeed(t, 3)
			ctx := t.Context()
			b, e := repository.NewBookRepository().Get(ctx, f.pool, f.user, f.book)
			if e != nil {
				t.Fatal(e)
			}
			calls := 0
			ft := wave08Fetcher(func(_ context.Context, target string) (*fetcher.Response, error) {
				calls++
				return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<body>fixture</body>")}, nil
			})
			s := NewContentService(f.pool, ft, nil, cache.NewMemory(), nil, nil)
			s.pool = batch5FaultPool{f.pool, table, context.DeadlineExceeded}
			i := 0
			_, e = s.get(ctx, f.user, f.book, &i, nil, b, false)
			t.Logf("fault=%v fetches=%d", e, calls)
			if !errors.Is(e, context.DeadlineExceeded) || errors.Is(e, repository.ErrInvalidArgument) || calls != 0 {
				t.Fatal(e, calls)
			}
		})
	}
}

type batch5TOCFetcher struct{}

func (batch5TOCFetcher) Get(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(`<ul><li><a href="/duplicate">Title alpha</a></li><li><a href="/duplicate">Title beta</a></li></ul>`)}, nil
}
func TestBatch5YLB033DuplicateTOC(t *testing.T) {
	f := relocationSeed(t, 3)
	ctx := t.Context()
	execConsistencySQL(t, f.pool, `UPDATE book_sources SET rules='{"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"}}' WHERE id=$1`, f.b)
	s := NewTOCService(f.pool, batch5TOCFetcher{}, nil)
	b, e := s.books.Get(ctx, f.pool, f.user, f.book)
	if e != nil {
		t.Fatal(e)
	}
	src, e := s.sources.Get(ctx, f.pool, f.user, f.b)
	if e != nil {
		t.Fatal(e)
	}
	before, e := s.chapters.GetTOC(ctx, f.pool, f.user, f.book, f.b)
	if e != nil {
		t.Fatal(e)
	}
	e = s.refresh(ctx, f.user, b, src)
	var pgErr *pgconn.PgError
	raw := errors.As(e, &pgErr)
	code := ""
	if raw {
		code = pgErr.Code
	}
	var failures int
	var failureCode string
	if q := f.pool.QueryRow(ctx, `SELECT count(*),coalesce(max(error_code),'') FROM source_failures WHERE source_id=$1`, f.b).Scan(&failures, &failureCode); q != nil {
		t.Fatal(q)
	}
	after, q := s.chapters.GetTOC(ctx, f.pool, f.user, f.book, f.b)
	t.Logf("error=%v raw_pg_code=%s failures=%d error_code=%s", e, code, failures, failureCode)
	if !errors.Is(e, sandbox.ErrRuleExecution) || failures != 1 || failureCode != "rule_execution_failed" || q != nil || !sameTOCSnapshot(before, after) {
		t.Fatal("duplicate not safely classified or rollback failed", e, failures, failureCode, q)
	}
}

func batch5Session(t *testing.T, f relocationFixture) uuid.UUID {
	t.Helper()
	id := uuid.New()
	execConsistencySQL(t, f.pool, `INSERT INTO browser_sessions(id,user_id,secret_hash,persistent,expires_at) VALUES($1,$2,sha256($1::uuid::text::bytea),false,statement_timestamp()+interval '1 hour')`, id, f.user)
	return id
}
func TestBatch5YLB034RevocationOwnership(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("all=%v", all), func(t *testing.T) {
			f := relocationSeed(t, 1)
			ctx := t.Context()
			old, newID := batch5Session(t, f), batch5Session(t, f)
			a, e := NewBrowserSessions(f.pool, 30)
			if e != nil {
				t.Fatal(e)
			}
			p := BrowserPrincipal{UserID: f.user, DeviceSessionID: old}
			execConsistencySQL(t, f.pool, `UPDATE browser_sessions SET revoked_at=statement_timestamp() WHERE id=$1`, old)
			if all {
				e = a.RevokeAll(ctx, p)
			} else {
				e = a.Revoke(ctx, p, newID)
			}
			var revoked bool
			if q := f.pool.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM browser_sessions WHERE id=$1`, newID).Scan(&revoked); q != nil {
				t.Fatal(q)
			}
			t.Logf("stale actor error=%v new_session_revoked=%v", e, revoked)
			if !errors.Is(e, ErrUnauthorized) || revoked {
				t.Error(e, revoked)
			}
			p = BrowserPrincipal{UserID: f.user, DeviceSessionID: newID}
			if !revoked {
				if e = a.Revoke(ctx, p, uuid.New()); e != nil {
					t.Error("valid actor idempotence", e)
				}
			}
			execConsistencySQL(t, f.pool, `UPDATE users SET is_disabled=true WHERE id=$1`, f.user)
			if all {
				e = a.RevokeAll(ctx, p)
			} else {
				e = a.Revoke(ctx, p, newID)
			}
			if !errors.Is(e, ErrUnauthorized) {
				t.Error("disabled actor", e)
			}
			if e = a.RevokeAll(ctx, BrowserPrincipal{UserID: uuid.New(), DeviceSessionID: uuid.New()}); !errors.Is(e, ErrUnauthorized) {
				t.Error("missing user", e)
			}
		})
	}
}
func TestBatch5YLB034QueuedRevocation(t *testing.T) {
	for _, all := range []bool{false, true} {
		t.Run(fmt.Sprintf("all=%v", all), func(t *testing.T) {
			f := relocationSeed(t, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			old, newID := batch5Session(t, f), batch5Session(t, f)
			tx, e := f.pool.Begin(ctx)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback(context.Background())
			if _, e = tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", f.user); e != nil {
				t.Fatal(e)
			}
			if _, e = tx.Exec(ctx, "UPDATE browser_sessions SET revoked_at=statement_timestamp() WHERE id=$1", old); e != nil {
				t.Fatal(e)
			}
			started := make(chan struct{}, 1)
			traced := consistencyPool(t, f.pool, &consistencyTracer{match: func(q string) bool {
				if strings.Contains(q, "FOR UPDATE") || strings.Contains(q, "UPDATE public.browser_sessions") {
					select {
					case started <- struct{}{}:
					default:
					}
				}
				return false
			}})
			a, e := NewBrowserSessions(traced, 30)
			if e != nil {
				t.Fatal(e)
			}
			p := BrowserPrincipal{UserID: f.user, DeviceSessionID: old}
			done := make(chan error, 1)
			go func() {
				if all {
					done <- a.RevokeAll(ctx, p)
				} else {
					done <- a.Revoke(ctx, p, newID)
				}
			}()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("revocation did not start")
			}
			if e = tx.Commit(ctx); e != nil {
				t.Fatal(e)
			}
			select {
			case e = <-done:
			case <-ctx.Done():
				t.Fatal("revocation stuck")
			}
			var revoked bool
			if q := f.pool.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM browser_sessions WHERE id=$1", newID).Scan(&revoked); q != nil {
				t.Fatal(q)
			}
			t.Logf("queued stale actor outcome=%v new_session_revoked=%v", e, revoked)
			if !errors.Is(e, ErrUnauthorized) || revoked {
				t.Fatal(e, revoked)
			}
		})
	}
}
