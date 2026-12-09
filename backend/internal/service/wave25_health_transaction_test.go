//go:build integration

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

type wave25Event struct {
	pid    uint32
	state  byte
	sql    string
	budget time.Duration
}

type wave25EventKey struct{}
type wave25OperationKey struct{}

type wave25Tracer struct {
	before func(context.Context, wave25Event)
	after  func(context.Context, wave25Event, error)
}

func (tr wave25Tracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	sql := strings.Join(strings.Fields(data.SQL), " ")
	e := wave25Event{pid: conn.PgConn().PID(), state: conn.PgConn().TxStatus(), sql: sql}
	if end, ok := ctx.Deadline(); ok {
		e.budget = time.Until(end)
	}
	if tr.before != nil {
		tr.before(ctx, e)
	}
	return context.WithValue(ctx, wave25EventKey{}, e)
}

func (tr wave25Tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if tr.after != nil {
		tr.after(ctx, ctx.Value(wave25EventKey{}).(wave25Event), data.Err)
	}
}

func (e wave25Event) sourceWrite() bool {
	return strings.HasPrefix(e.sql, "UPDATE book_sources SET failure_count")
}

func (e wave25Event) failureWrite() bool {
	return strings.HasPrefix(e.sql, "UPDATE source_failures") || strings.HasPrefix(e.sql, "INSERT INTO source_failures")
}

func wave25Pool(t *testing.T, db *pgxpool.Pool, tr wave25Tracer) *pgxpool.Pool {
	t.Helper()
	config := db.Config()
	config.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func wave25Receive[T any](t *testing.T, ctx context.Context, ch <-chan T, label string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("%s: %v", label, ctx.Err())
	}
	var zero T
	return zero
}

func wave25Wait(t *testing.T, ctx context.Context, db *pgxpool.Pool, waiter, blocker wave25Event) {
	t.Helper()
	if waiter.pid == blocker.pid {
		t.Fatal("waiter and blocker must have different PG connections")
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		var typ, event string
		err := db.QueryRow(ctx, "SELECT $2::int=ANY(pg_blocking_pids(pid)),coalesce(wait_event_type,''),coalesce(wait_event,'') FROM pg_stat_activity WHERE pid=$1", waiter.pid, blocker.pid).Scan(&blocked, &typ, &event)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		if blocked && typ == "Lock" {
			t.Logf("PG wait waiter=%d blocker=%d lock=%s/%s waiter_tx=%c holder_tx=%c statement=%q", waiter.pid, blocker.pid, typ, event, waiter.state, blocker.state, waiter.sql)
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("expected PG lock dependency waiter=%d blocker=%d", waiter.pid, blocker.pid)
		}
	}
}

type wave25State struct {
	count, active, total, response int
	version                        int64
	lastChecked, lastSuccess       *time.Time
	records, snapshot              string
}

func wave25Read(t *testing.T, db *pgxpool.Pool, user, source uuid.UUID) wave25State {
	t.Helper()
	var s wave25State
	if err := db.QueryRow(t.Context(), "SELECT failure_count,respond_time,version,last_checked_at,last_success_at,to_jsonb(s)::text FROM book_sources s WHERE user_id=$1 AND id=$2", user, source).Scan(&s.count, &s.response, &s.version, &s.lastChecked, &s.lastSuccess, &s.snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(t.Context(), "SELECT count(*) FILTER (WHERE resolved_at IS NULL),count(*),coalesce(jsonb_agg(to_jsonb(f) ORDER BY id),'[]')::text FROM source_failures f WHERE user_id=$1 AND source_id=$2", user, source).Scan(&s.active, &s.total, &s.records); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s wave25State) identical(b wave25State) bool {
	return s.snapshot == b.snapshot && s.records == b.records
}

func wave25Source(t *testing.T, pool *pgxpool.Pool, user uuid.UUID, url string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pool.QueryRow(t.Context(), "INSERT INTO book_sources(user_id,book_source_url,book_source_name,respond_time,rules) VALUES($1,$2,'wave25 source',100,'{\"toc\":{\"chapterList\":\"ul li\",\"chapterName\":\"a@text\",\"chapterUrl\":\"a@href\"}}') RETURNING id", user, url).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func wave25Record(ctx context.Context, store pgSourceHealthStore, success bool, user, source uuid.UUID, label string) error {
	if success {
		return store.RecordSuccess(ctx, user, source, 120)
	}
	return store.RecordFailure(ctx, user, source, "network", label, "synthetic failure", time.Minute)
}

func wave25StateCode(err error) string {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		return pgerr.Code
	}
	return ""
}

func TestWave25HealthInterleaving(t *testing.T) {
	for _, successFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("success_first_%t", successFirst), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db := testutil.TestPool(t)
			repo := repository.NewSourceHealthRepository()
			owner, peer := seedUserForServiceTest(t, db), seedUserForServiceTest(t, db)
			source := wave25Source(t, db, owner, "https://wave25.invalid/interleaving")
			other := wave25Source(t, db, owner, "https://wave25.invalid/other")
			foreign := wave25Source(t, db, peer, "https://wave25-peer.invalid/source")
			control := pgSourceHealthStore{pool: db, repo: repo}
			for _, v := range []struct{ u, s uuid.UUID }{{owner, source}, {peer, foreign}} {
				if err := wave25Record(ctx, control, false, v.u, v.s, "prior"); err != nil {
					t.Fatal(err)
				}
			}
			before, peerBefore := wave25Read(t, db, owner, source), wave25Read(t, db, peer, foreign)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			firstWrite, secondStart := make(chan wave25Event, 1), make(chan wave25Event, 1)
			var firstSource, firstFinish, secondFinish wave25Event
			pool := wave25Pool(t, db, wave25Tracer{
				before: func(ctx context.Context, e wave25Event) {
					switch ctx.Value(wave25OperationKey{}) {
					case "first":
						if e.failureWrite() {
							firstFinish = e
							firstWrite <- e
							select {
							case <-gate:
							case <-ctx.Done():
							}
						}
					case "second":
						if e.sourceWrite() {
							secondStart <- e
						}
						if e.failureWrite() {
							secondFinish = e
						}
					}
				},
				after: func(ctx context.Context, e wave25Event, err error) {
					if ctx.Value(wave25OperationKey{}) == "first" && e.sourceWrite() && err == nil {
						firstSource = e
					}
				},
			})
			store := pgSourceHealthStore{pool: pool, repo: repo}
			first, second := make(chan error, 1), make(chan error, 1)
			go func() {
				first <- wave25Record(context.WithValue(ctx, wave25OperationKey{}, "first"), store, successFirst, owner, source, "first_failure")
			}()
			at := wave25Receive(t, ctx, firstWrite, "first operation second statement")
			during := wave25Read(t, db, owner, source)
			t.Logf("first source PID=%d tx=%c, second SQL PID=%d tx=%c, outsider unchanged=%t before=%s %s during=%s %s",
				firstSource.pid, firstSource.state, at.pid, at.state, before.identical(during), before.snapshot, before.records, during.snapshot, during.records)
			if err := wave25Record(ctx, control, false, owner, other, "other_source"); err != nil {
				t.Fatal(err)
			}
			otherState := wave25Read(t, db, owner, other)
			if otherState.count != 1 || otherState.active != 1 {
				t.Fatal("different source lost its separate matching pair")
			}
			go func() {
				second <- wave25Record(context.WithValue(ctx, wave25OperationKey{}, "second"), store, !successFirst, owner, source, "second_failure")
			}()
			waiter := wave25Receive(t, ctx, secondStart, "second operation source statement")
			if at.state == 'T' {
				wave25Wait(t, ctx, db, waiter, at)
				release()
				if err := wave25Receive(t, ctx, second, "serialized second outcome"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := wave25Receive(t, ctx, second, "non-atomic second outcome"); err != nil {
					t.Fatal(err)
				}
				t.Log("second operation committed both statements while first operation waited before its second statement")
				release()
			}
			if err := wave25Receive(t, ctx, first, "first outcome"); err != nil {
				t.Fatal(err)
			}
			after := wave25Read(t, db, owner, source)
			t.Logf("completed source version=%d count=%d active=%d total=%d response=%d records=%s source=%s", after.version, after.count, after.active, after.total, after.response, after.records, after.snapshot)
			want := 0
			if successFirst {
				want = 1
			}
			if after.count != want || after.active != want || after.total != 2 || after.response != 105 || after.version != before.version+2 || after.lastChecked == nil || after.lastSuccess == nil {
				t.Errorf("non-serial persisted outcome count=%d active=%d want=%d/%d", after.count, after.active, want, want)
			}
			if !before.identical(during) || firstSource.state != 'T' || firstSource.pid != firstFinish.pid || secondFinish.state != 'T' || secondFinish.pid != waiter.pid {
				t.Error("source mutation became visible before its matching failure-record statement or used a different transaction")
			}
			if !peerBefore.identical(wave25Read(t, db, peer, foreign)) {
				t.Error("peer source changed")
			}
		})
	}
}

func wave25BlockFailures(t *testing.T, ctx context.Context, db *pgxpool.Pool) (pgx.Tx, wave25Event) {
	t.Helper()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err = tx.Exec(ctx, "LOCK TABLE source_failures IN SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	return tx, wave25Event{pid: tx.Conn().PgConn().PID(), state: 'T'}
}

func TestWave25HealthCancellation(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(fmt.Sprintf("success_%t", success), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db := testutil.TestPool(t)
			owner := seedUserForServiceTest(t, db)
			source := wave25Source(t, db, owner, "https://wave25.invalid/cancel")
			repo := repository.NewSourceHealthRepository()
			control := pgSourceHealthStore{pool: db, repo: repo}
			for i := 0; i < 2; i++ {
				if err := wave25Record(ctx, control, false, owner, source, fmt.Sprintf("prior_%d", i)); err != nil {
					t.Fatal(err)
				}
			}
			before := wave25Read(t, db, owner, source)
			if before.count != 2 || before.active != 2 || before.total != 2 || before.lastChecked == nil || before.lastSuccess != nil {
				t.Fatal("normal consecutive failure control")
			}
			holder, blocker := wave25BlockFailures(t, ctx, db)
			at := make(chan wave25Event, 1)
			var sourceWrite wave25Event
			pool := wave25Pool(t, db, wave25Tracer{before: func(_ context.Context, e wave25Event) {
				if e.failureWrite() {
					at <- e
				}
			}, after: func(_ context.Context, e wave25Event, err error) {
				if err == nil && e.sourceWrite() {
					sourceWrite = e
				}
			}})
			store := pgSourceHealthStore{pool: pool, repo: repo}
			done := make(chan error, 1)
			go func() { done <- wave25Record(ctx, store, success, owner, source, "cancelled") }()
			waiter := wave25Receive(t, ctx, at, "second statement lock")
			wave25Wait(t, ctx, db, waiter, blocker)
			during := wave25Read(t, db, owner, source)
			var didCancel bool
			if err := db.QueryRow(ctx, "SELECT pg_cancel_backend($1::int)", waiter.pid).Scan(&didCancel); err != nil || !didCancel {
				t.Fatalf("cancel PID=%d: %t %v", waiter.pid, didCancel, err)
			}
			err := wave25Receive(t, ctx, done, "return actual cancellation")
			after := wave25Read(t, db, owner, source)
			t.Logf("second stage SQLSTATE=%s source_pid=%d second_pid=%d source_tx=%c second_tx=%c outsider_unchanged=%t after_unchanged=%t before=%s %s after=%s %s", wave25StateCode(err), sourceWrite.pid, waiter.pid, sourceWrite.state, waiter.state, before.identical(during), before.identical(after), before.snapshot, before.records, after.snapshot, after.records)
			if wave25StateCode(err) != "57014" {
				t.Fatalf("missing PG statement-cancel error: %v", err)
			}
			if !before.identical(during) || !before.identical(after) || sourceWrite.pid != waiter.pid || waiter.state != 'T' {
				t.Error("a partial source update escaped rollback")
			}
			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if err := wave25Record(ctx, control, success, owner, source, "retry"); err != nil {
				t.Fatalf("retry failed: %v", err)
			}
			retry := wave25Read(t, db, owner, source)
			if success && (retry.count != 0 || retry.active != 0 || retry.total != 2) {
				t.Error("retry did not resolve both failures")
			}
			if !success && (retry.count != after.count+1 || retry.active != 3 || retry.total != 3) {
				t.Error("retry did not append one failure")
			}
		})
	}
}

type wave25TOCFetcher struct {
	failure bool
	calls   int
}

func (f *wave25TOCFetcher) Get(_ context.Context, url string, _ http.Header) (*fetcher.Response, error) {
	f.calls++
	if f.failure {
		return &fetcher.Response{StatusCode: 503, FinalURL: url}, nil
	}
	return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte("<ul><li><a href='/chapter'>Synthetic chapter</a></li></ul>")}, nil
}

func TestWave25HealthTOCService(t *testing.T) {
	for _, test := range []struct{ failure, timeout bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("failure_%t_budget_%t", test.failure, test.timeout), func(t *testing.T) {
			db := testutil.TestPool(t)
			owner := seedUserForServiceTest(t, db)
			const url = "https://wave25.invalid/toc"
			source := wave25Source(t, db, owner, url)
			var book uuid.UUID
			if err := db.QueryRow(t.Context(), "INSERT INTO books(user_id,name,active_source_id,active_book_url) VALUES($1,'Wave25 TOC',$2,$3) RETURNING id", owner, source, url).Scan(&book); err != nil {
				t.Fatal(err)
			}
			before := wave25Read(t, db, owner, source)
			if test.timeout {
				holder, blocker := wave25BlockFailures(t, t.Context(), db)
				defer holder.Rollback(context.Background())
				t.Logf("budget control independent blocker PID=%d", blocker.pid)
			}
			fetcherStub := &wave25TOCFetcher{failure: test.failure}
			var observed wave25Event
			pool := wave25Pool(t, db, wave25Tracer{before: func(_ context.Context, e wave25Event) {
				if e.failureWrite() {
					observed = e
				}
			}})
			var log bytes.Buffer
			health := NewSourceHealthService(pool, slog.New(slog.NewTextHandler(&log, nil)))
			toc := NewTOCService(db, fetcherStub, nil).WithHealth(health)
			result, err := toc.GetChapters(t.Context(), owner, book, nil, true)
			var upstream *fetcher.HTTPStatusError
			if test.failure {
				if !errors.As(err, &upstream) || upstream.StatusCode != 503 {
					t.Fatalf("original TOC failure contract: %v", err)
				}
			} else if err != nil || result == nil || result.Total != 1 || result.SourceID != source {
				t.Fatalf("normal TOC result changed: %+v %v", result, err)
			}
			after := wave25Read(t, db, owner, source)
			t.Logf("real TOC outcome failure=%t budget=%t source_fetches=%d remaining_context=%s pid=%d tx=%c source_version=%d/%d count=%d active=%d log=%q", test.failure, test.timeout, fetcherStub.calls, observed.budget, observed.pid, observed.state, before.version, after.version, after.count, after.active, log.String())
			if fetcherStub.calls != 1 || observed.budget <= 0 || observed.budget > 500*time.Millisecond {
				t.Error("incorrect 500 ms context budget or missing service call")
			}
			if test.timeout {
				if !before.identical(after) || !strings.Contains(log.String(), "context deadline exceeded") {
					t.Error("service deadline did not roll back all telemetry while retaining its normal TOC contract")
				}
			} else if after.version != before.version+1 || after.lastChecked == nil || (test.failure && (after.count != 1 || after.active != 1 || !strings.Contains(after.records, "source_request_failed"))) || (!test.failure && (after.count != 0 || after.total != 0 || after.lastSuccess == nil)) {
				t.Error("ordinary service telemetry did not persist its exact outcome")
			}
			if !test.timeout && test.failure {
				if err := NewSourceService(db).Delete(t.Context(), owner, source); err != nil {
					t.Fatal(err)
				}
				var rows int
				if err := db.QueryRow(t.Context(), "SELECT count(*) FROM source_failures WHERE user_id=$1 AND source_id=$2", owner, source).Scan(&rows); err != nil || rows != 0 {
					t.Fatalf("source-delete cascade rows=%d err=%v", rows, err)
				}
			}
		})
	}
}
