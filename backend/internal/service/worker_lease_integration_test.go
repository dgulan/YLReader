//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

const testLeaseTTL = 600 * time.Millisecond

func stopLeaseTestPool(t *testing.T, wp *WorkerPool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wp.Shutdown(ctx)
	select {
	case <-wp.done:
	default:
		t.Error("worker and heartbeat did not exit before Shutdown returned")
	}
}

func seedLeaseJob(t *testing.T, pool *pgxpool.Pool, owner uuid.UUID) (uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	book, src := uuid.New(), uuid.New()
	p, err := json.Marshal(map[string]string{"book_id": book.String(), "source_id": src.String()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := repository.NewJobRepository().Create(t.Context(), pool, owner, "full_cache", p)
	if err != nil {
		t.Fatal(err)
	}
	return j.ID, book, src
}

func awaitLeaseExecution(t *testing.T, started <-chan *jobExecution) *jobExecution {
	t.Helper()
	select {
	case x := <-started:
		if x == nil || x.job.ExpiresAt == nil {
			t.Fatal("executor did not receive a real lease")
		}
		return x
	case <-time.After(5 * time.Second):
		t.Fatal("worker never entered the claimed job")
		return nil
	}
}

func awaitLeaseStatus(t *testing.T, pool *pgxpool.Pool, owner, id uuid.UUID, want string) *repository.Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := repository.NewJobRepository()
	for {
		j, err := r.GetByID(ctx, pool, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == want {
			return j
		}
		if j.Status != "running" && j.Status != "queued" {
			t.Fatalf("unexpected final status %s; want %s", j.Status, want)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("job did not reach %s; last %s", want, j.Status)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestWorkerLeaseHeartbeatSurvivesMultipleTTLAndReapers(t *testing.T) {
	pool := testutil.TestPool(t)
	owner := seedUserForServiceTest(t, pool)
	id, _, _ := seedLeaseJob(t, pool, owner)
	r := repository.NewJobRepository()
	wp := NewWorkerPool(pool, 1, nil).WithLeaseTTL(testLeaseTTL).WithReaperInterval(50 * time.Millisecond)
	other := NewWorkerPool(pool, 1, nil).WithReaperInterval(50 * time.Millisecond)
	started := make(chan *jobExecution, 1)
	finish := make(chan struct{})
	wp.SetExecuteFunc(func(ctx context.Context, jobID uuid.UUID) error {
		x, _ := ctx.Value(jobExecutionKey{}).(*jobExecution)
		started <- x
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-finish:
			return writeJobTerminal(ctx, r, pool, x, func(c context.Context, q repository.Querier) error {
				return r.MarkSucceeded(c, q, jobID, 100, map[string]any{"synthetic": true}, x.claim)
			})
		}
	})
	other.Start(t.Context())
	t.Cleanup(func() { stopLeaseTestPool(t, other) })
	wp.Start(t.Context())
	t.Cleanup(func() { stopLeaseTestPool(t, wp) })
	x := awaitLeaseExecution(t, started)
	if x.claim.ID != id {
		t.Fatal("wrong claim")
	}
	initial := *x.job.ExpiresAt
	time.Sleep(2*testLeaseTTL + 100*time.Millisecond)
	row, err := r.GetByID(t.Context(), pool, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "running" || row.ExpiresAt == nil || !row.ExpiresAt.After(initial) {
		t.Fatalf("long active claim not renewed: %+v", row)
	}
	var live bool
	if err := pool.QueryRow(t.Context(), "SELECT expires_at>now() FROM jobs WHERE id=$1", id).Scan(&live); err != nil || !live {
		t.Fatalf("DB lease not current: %v %v", live, err)
	}
	close(finish)
	final := awaitLeaseStatus(t, pool, owner, id, "succeeded")
	if final.Progress != 100 || final.FinishedAt == nil {
		t.Fatalf("wrong final row %+v", final)
	}
	t.Logf("one job survived two TTLs (%v), two concurrent reapers, then succeeded; DB lease advanced by %v", 2*testLeaseTTL, row.ExpiresAt.Sub(initial))
}

func TestWorkerLeaseHeartbeatCancelsOnOwnershipLoss(t *testing.T) {
	for _, mode := range []string{"cancel", "reap"} {
		t.Run(mode, func(t *testing.T) {
			pool := testutil.TestPool(t)
			owner := seedUserForServiceTest(t, pool)
			id, book, src := seedLeaseJob(t, pool, owner)
			r := repository.NewJobRepository()
			wp := NewWorkerPool(pool, 1, nil).WithLeaseTTL(testLeaseTTL).WithReaperInterval(50 * time.Millisecond)
			started := make(chan *jobExecution, 1)
			stopped := make(chan error, 1)
			wp.SetExecuteFunc(func(ctx context.Context, _ uuid.UUID) error {
				x, _ := ctx.Value(jobExecutionKey{}).(*jobExecution)
				started <- x
				<-ctx.Done()
				stopped <- ctx.Err()
				return ctx.Err()
			})
			wp.Start(t.Context())
			t.Cleanup(func() { stopLeaseTestPool(t, wp) })
			x := awaitLeaseExecution(t, started)
			if x.claim.ID != id {
				t.Fatal("wrong claim")
			}
			want := "canceled"
			if mode == "cancel" {
				// Direct repository mutation: only the heartbeat, not JobService's
				// in-process cancellation registry, can stop this callback.
				if ok, err := r.Cancel(t.Context(), pool, owner, id); !ok || err != nil {
					t.Fatalf("external cancel %v %v", ok, err)
				}
			} else {
				want = "failed"
				tx, err := pool.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(context.Background())
				if _, err = tx.Exec(t.Context(), "UPDATE jobs SET expires_at=now()-interval '1 millisecond' WHERE id=$1", id); err != nil {
					t.Fatal(err)
				}
				// Commit expiry and reap atomically so an intervening heartbeat
				// cannot renew the fixture lease before the reclaim.
				if n, err := r.ReclaimExpired(t.Context(), tx, repository.DefaultLegacyJobMaxAge); err != nil || n != 1 {
					t.Fatalf("external reclaim=%d %v", n, err)
				}
				if err = tx.Commit(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-stopped:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("wrong cancellation %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("heartbeat did not cancel a lost claim")
			}
			stopLeaseTestPool(t, wp)
			if err := r.MarkSucceeded(t.Context(), pool, id, 100, nil, x.claim); !errors.Is(err, repository.ErrJobOwnership) {
				t.Fatalf("late success: %v", err)
			}
			if err := r.MarkFailed(t.Context(), pool, id, "late", "late", x.claim); !errors.Is(err, repository.ErrJobOwnership) {
				t.Fatalf("late failure: %v", err)
			}
			if err := r.UpdateProgress(t.Context(), pool, id, 100, x.claim); !errors.Is(err, repository.ErrJobOwnership) {
				t.Fatalf("late progress: %v", err)
			}
			final := awaitLeaseStatus(t, pool, owner, id, want)
			if want == "failed" && (final.ErrorCode == nil || *final.ErrorCode != "worker_lease_expired") {
				t.Fatalf("wrong reclaim code: %+v", final)
			}
			if active, err := r.HasActiveFullCache(t.Context(), pool, owner, book, src); err != nil || active {
				t.Fatalf("active full cache remains %v %v", active, err)
			}
			t.Logf("external %s stopped local execution via heartbeat; terminal preserved; full_cache lock cleared", mode)
		})
	}
}

func TestWorkerLeaseHeartbeatStopsOnPanic(t *testing.T) {
	pool := testutil.TestPool(t)
	owner := seedUserForServiceTest(t, pool)
	id, _, _ := seedLeaseJob(t, pool, owner)
	wp := NewWorkerPool(pool, 1, nil).WithLeaseTTL(testLeaseTTL).WithReaperInterval(50 * time.Millisecond)
	started := make(chan *jobExecution, 1)
	wp.SetExecuteFunc(func(ctx context.Context, _ uuid.UUID) error {
		x, _ := ctx.Value(jobExecutionKey{}).(*jobExecution)
		started <- x
		panic("synthetic executor failure")
	})
	wp.Start(t.Context())
	t.Cleanup(func() { stopLeaseTestPool(t, wp) })
	awaitLeaseExecution(t, started)
	// If the per-claim goroutine escaped, it could keep renewing the orphan.
	final := awaitLeaseStatus(t, pool, owner, id, "failed")
	if final.ErrorCode == nil || *final.ErrorCode != "worker_lease_expired" {
		t.Fatalf("panic lease not correctly recovered %+v", final)
	}
	t.Log("panic path stopped and joined heartbeat; observer recovered expired job")
}

func TestWorkerLeaseShutdownJoinsActiveHeartbeat(t *testing.T) {
	pool := testutil.TestPool(t)
	owner := seedUserForServiceTest(t, pool)
	id, _, _ := seedLeaseJob(t, pool, owner)
	r := repository.NewJobRepository()
	wp := NewWorkerPool(pool, 1, nil).WithLeaseTTL(testLeaseTTL).WithReaperInterval(50 * time.Millisecond)
	started := make(chan *jobExecution, 1)
	wp.SetExecuteFunc(func(ctx context.Context, _ uuid.UUID) error {
		x, _ := ctx.Value(jobExecutionKey{}).(*jobExecution)
		started <- x
		<-ctx.Done()
		return ctx.Err()
	})
	wp.Start(t.Context())
	t.Cleanup(func() { stopLeaseTestPool(t, wp) })
	awaitLeaseExecution(t, started)
	stopLeaseTestPool(t, wp)
	before, err := r.GetByID(t.Context(), pool, owner, id)
	if err != nil || before.ExpiresAt == nil {
		t.Fatalf("lease after shutdown %+v %v", before, err)
	}
	time.Sleep(testLeaseTTL + 100*time.Millisecond)
	after, err := r.GetByID(t.Context(), pool, owner, id)
	if err != nil || after.ExpiresAt == nil || !before.ExpiresAt.Equal(*after.ExpiresAt) {
		t.Fatalf("heartbeat survived Shutdown %+v %v", after, err)
	}
	if n, err := r.ReclaimExpired(t.Context(), pool, repository.DefaultLegacyJobMaxAge); err != nil || n != 1 {
		t.Fatalf("abandoned lease recovery %d %v", n, err)
	}
	t.Log("Shutdown joined all active goroutines; lease stopped advancing; then reclaimed")
}
