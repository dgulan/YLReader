//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

type batch2ObservedTx struct {
	pgx.Tx
	rollbackLive bool
}

func (t *batch2ObservedTx) Rollback(c context.Context) error {
	t.rollbackLive = c.Err() == nil
	return t.Tx.Rollback(c)
}

type batch2ObservedPool struct {
	transactionPool
	tx *batch2ObservedTx
}

func (p *batch2ObservedPool) Begin(c context.Context) (pgx.Tx, error) {
	tx, e := p.transactionPool.Begin(c)
	if e != nil {
		return nil, e
	}
	p.tx = &batch2ObservedTx{Tx: tx}
	return p.tx, nil
}

func TestBatch2RealTimedRollback(t *testing.T) {
	p := testutil.TestPool(t)
	q := &batch2ObservedPool{transactionPool: p}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	e := boundedJobWrite(ctx, q, func(c context.Context, tx repository.Querier) error {
		if _, e := tx.Exec(c, "SELECT pg_advisory_xact_lock(550042)"); e != nil {
			return e
		}
		if _, e := tx.Exec(c, "SET LOCAL statement_timeout='40ms'"); e != nil {
			return e
		}
		_, statementErr := tx.Exec(c, "SELECT pg_sleep(1)")
		var pgErr *pgconn.PgError
		if !errors.As(statementErr, &pgErr) || pgErr.Code != "57014" {
			t.Fatalf("expected server statement timeout: %v", statementErr)
		}
		<-c.Done()
		return errors.Join(c.Err(), statementErr)
	})
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("timeout %v", e)
	}
	if q.tx == nil || !q.tx.rollbackLive {
		t.Fatal("rollback used expired control context")
	}
	tx, e := p.Begin(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(t.Context())
	var ok bool
	if e = tx.QueryRow(t.Context(), "SELECT pg_try_advisory_xact_lock(550042)").Scan(&ok); e != nil || !ok {
		t.Fatalf("advisory lock leaked: %v %v", ok, e)
	}
	t.Log("live detached ROLLBACK released real PG advisory transaction lock")
}

func batch2JobFixture(t *testing.T, rules string, ft Fetcher, sb *sandbox.Sandbox) (relocationFixture, *WorkerPool, *JobService) {
	t.Helper()
	f := relocationSeed(t, 3)
	execConsistencySQL(t, f.pool, "UPDATE book_sources SET rules=$1::jsonb WHERE id=$2", rules, f.b)
	wp := NewWorkerPool(f.pool, 1, nil)
	js := NewJobService(f.pool, NewContentService(f.pool, ft, sb, cache.NewMemory(), nil, nil), wp, nil).WithTOC(NewTOCService(f.pool, ft, sb))
	wp.SetExecuteFunc(js.ExecuteJob)
	return f, wp, js
}
func batch2Final(t *testing.T, f relocationFixture, js *JobService, id uuid.UUID, code string) {
	t.Helper()
	j, e := js.jobs.GetByID(t.Context(), f.pool, f.user, id)
	if e != nil || j.Status != "failed" || j.ErrorCode == nil || *j.ErrorCode != code {
		t.Fatalf("terminal expected %s: %+v %v", code, j, e)
	}
	active, e := js.jobs.HasActiveFullCache(t.Context(), f.pool, f.user, f.book, f.b)
	if e != nil || active {
		t.Fatalf("active lock remains: %v %v", active, e)
	}
}
func TestBatch2RealRuleAndTOCTerminal(t *testing.T) {
	for _, tc := range []struct{ name, rule, code string }{{"syntax", "p[", "content_unavailable"}, {"timeout", "@js:while(true){}", "source_timeout"}} {
		t.Run(tc.name, func(t *testing.T) {
			ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
				return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<p>fixture</p>")}, nil
			})
			rules, _ := json.Marshal(map[string]any{"ruleContent": map[string]string{"content": tc.rule}})
			f, wp, js := batch2JobFixture(t, string(rules), ft, sandbox.New(sandbox.Config{ScriptTimeout: 40 * time.Millisecond}, nil))
			from, to := 0, 0
			j, e := js.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b, FromChapter: &from, ToChapter: &to})
			if e != nil {
				t.Fatal(e)
			}
			if !wp.executeNext(t.Context()) {
				t.Fatal("no job claim")
			}
			batch2Final(t, f, js, j.ID, tc.code)
		})
	}
	t.Run("toc-no-source", func(t *testing.T) {
		ft := wave08Fetcher(func(context.Context, string) (*fetcher.Response, error) {
			t.Fatal("no source must not fetch")
			return nil, nil
		})
		f, wp, js := batch2JobFixture(t, `{"ruleContent":{"content":"p@text"}}`, ft, nil)
		execConsistencySQL(t, f.pool, "UPDATE books SET active_source_id=NULL,active_book_url=NULL WHERE id=$1", f.book)
		raw, _ := json.Marshal(map[string]string{"book_id": f.book.String()})
		j, e := js.jobs.Create(t.Context(), f.pool, f.user, "toc_refresh", raw)
		if e != nil {
			t.Fatal(e)
		}
		if !wp.executeNext(t.Context()) {
			t.Fatal("no TOC claim")
		}
		batch2Final(t, f, js, j.ID, "source_request_failed")
	})
}
func TestBatch2RealSourceRemovedOrDisabled(t *testing.T) {
	for _, mode := range []string{"delete", "disable"} {
		t.Run(mode, func(t *testing.T) {
			var f relocationFixture
			var calls atomic.Int32
			ft := wave08Fetcher(func(c context.Context, u string) (*fetcher.Response, error) {
				if calls.Add(1) == 1 {
					sql := "UPDATE book_sources SET enabled=false WHERE id=$1"
					if mode == "delete" {
						sql = "DELETE FROM book_sources WHERE id=$1"
					}
					if _, e := f.pool.Exec(c, sql, f.b); e != nil {
						return nil, e
					}
					if mode == "delete" {
						return nil, fetcher.ErrUpstreamError
					}
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<p>fixture</p>")}, nil
			})
			var wp *WorkerPool
			var js *JobService
			f, wp, js = batch2JobFixture(t, `{"ruleContent":{"content":"p@text"}}`, ft, nil)
			j, e := js.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b})
			if e != nil {
				t.Fatal(e)
			}
			if !wp.executeNext(t.Context()) {
				t.Fatal("no job claim")
			}
			batch2Final(t, f, js, j.ID, "content_unavailable")
			if calls.Load() != 1 {
				t.Fatalf("fetched %d chapters, want 1", calls.Load())
			}
			if mode == "disable" {
				execConsistencySQL(t, f.pool, "UPDATE book_sources SET enabled=true WHERE id=$1", f.b)
				if _, e = js.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b}); e != nil {
					t.Fatalf("new job blocked: %v", e)
				}
			}
			t.Logf("%s terminal failed; subsequent chapter fetches zero", mode)
		})
	}
}
func TestBatch2RealGracefulShutdown(t *testing.T) {
	f := relocationSeed(t, 3)
	entered := make(chan struct{})
	ft := wave08Fetcher(func(c context.Context, u string) (*fetcher.Response, error) {
		close(entered)
		<-c.Done()
		return nil, c.Err()
	})
	wp := NewWorkerPool(f.pool, 1, nil)
	js := NewJobService(f.pool, NewContentService(f.pool, ft, nil, cache.NewMemory(), nil, nil), wp, nil)
	wp.SetExecuteFunc(js.ExecuteJob)
	execConsistencySQL(t, f.pool, "UPDATE book_sources SET rules='{\"ruleContent\":{\"content\":\"p@text\"}}' WHERE id=$1", f.b)
	j, e := js.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b})
	if e != nil {
		t.Fatal(e)
	}
	runtimeCtx, cancelRuntime := context.WithCancel(t.Context())
	defer cancelRuntime()
	signalCtx, cancelSignal := context.WithCancel(runtimeCtx)
	defer cancelSignal()
	// Exercise the actual main.go wiring (not an invented parent context).
	raw, e := os.ReadFile("../../cmd/server/main.go")
	if e != nil {
		t.Fatal(e)
	}
	parent := runtimeCtx
	if strings.Contains(string(raw), "wp.Start(shutdownCtx)") {
		parent = signalCtx
	} else if !strings.Contains(string(raw), "wp.Start(ctx)") {
		t.Fatal("unknown main worker parent wiring")
	}
	wp.Start(parent)
	defer stopLeaseTestPool(t, wp)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}
	cancelSignal()
	if parent == signalCtx {
		select {
		case <-wp.done:
		case <-time.After(3 * time.Second):
			t.Fatal("old signal path did not stop")
		}
	}
	stopLeaseTestPool(t, wp)
	batch2Final(t, f, js, j.ID, "internal_error")
	t.Log(fmt.Sprintf("shutdown wrote terminal status after signal: %s", j.ID))
}
