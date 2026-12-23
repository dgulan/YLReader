//go:build integration

package repository

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"yreader/backend/internal/repository/testutil"
)

// claimTestJob follows the worker's ClaimNext -> returned row -> CheckClaim
// path. It never grants authority by assigning worker_id or attempts in SQL.
func claimTestJob(t *testing.T, ctx context.Context, repo *JobRepository, q Querier, queued *Job, worker string) JobClaim {
	t.Helper()
	running, err := repo.ClaimNext(ctx, q, worker, []string{queued.Type})
	if err != nil {
		t.Fatalf("claim queued test job: %v", err)
	}
	if running.ID != queued.ID || running.UserID != queued.UserID || running.Status != "running" ||
		running.WorkerID == nil || *running.WorkerID != worker || running.Attempts != queued.Attempts+1 ||
		running.StartedAt == nil || running.FinishedAt != nil {
		t.Fatalf("unexpected running claim: %+v", running)
	}
	claim := JobClaim{ID: running.ID, WorkerID: *running.WorkerID, Attempts: running.Attempts}
	if err := repo.CheckClaim(ctx, q, claim); err != nil {
		t.Fatalf("valid claim not recognized: %v", err)
	}
	return claim
}

func readJobTestRow(t *testing.T, ctx context.Context, repo *JobRepository, q Querier, owner, id uuid.UUID) *Job {
	t.Helper()
	row, err := repo.GetByID(ctx, q, owner, id)
	if err != nil {
		t.Fatalf("independent row readback: %v", err)
	}
	return row
}

func assertJobTestRowUnchanged(t *testing.T, ctx context.Context, repo *JobRepository, q Querier, before *Job) {
	t.Helper()
	after := readJobTestRow(t, ctx, repo, q, before.UserID, before.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("guarded write mutated a row: before=%+v after=%+v", before, after)
	}
}

func TestCanceledJobCannotBeOverwritten(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	uid := testutil.SeedUser(t, tx)
	ctx := context.Background()
	r := NewJobRepository()
	j, err := r.Create(ctx, tx, uid, "full_cache", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	claim := claimTestJob(t, ctx, r, tx, j, "terminal-cancel-test")
	if err := r.UpdateProgress(ctx, tx, j.ID, 37, claim); err != nil {
		t.Fatalf("current claimant could not advance progress: %v", err)
	}
	if got := readJobTestRow(t, ctx, r, tx, uid, j.ID); got.Status != "running" || got.Progress != 37 {
		t.Fatalf("running progress was not committed to the test transaction: %+v", got)
	}
	if ok, err := r.Cancel(ctx, tx, uid, j.ID); err != nil || !ok {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	canceled := readJobTestRow(t, ctx, r, tx, uid, j.ID)
	if canceled.Status != "canceled" || canceled.Progress != 37 || canceled.FinishedAt == nil ||
		canceled.Result != nil || canceled.ErrorCode != nil || canceled.ErrorMessage != nil {
		t.Fatalf("cancellation did not preserve progress and set a terminal row: %+v", canceled)
	}
	if err := r.CheckClaim(ctx, tx, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("cancellation did not invalidate the originally valid claim: %v", err)
	}
	if err := r.MarkFailed(ctx, tx, j.ID, "internal_error", "late failure", claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("late fail with the invalidated claim: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, canceled)
	if err := r.MarkSucceeded(ctx, tx, j.ID, 100, map[string]any{"late": true}, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("late success with the invalidated claim: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, canceled)
	if err := r.UpdateProgress(ctx, tx, j.ID, 38, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("late progress with the invalidated claim: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, canceled)
	t.Log("real claim advanced to progress 37; owner canceled; late fail/success/progress left the complete row unchanged")
}

func TestJobClaimOwnsProgressAndFailure(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	owner, peer := testutil.SeedUser(t, tx), testutil.SeedUser(t, tx)
	r := NewJobRepository()

	first, err := r.Create(ctx, tx, owner, "full_cache", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	claim := claimTestJob(t, ctx, r, tx, first, "owner-control-worker")
	second, err := r.Create(ctx, tx, peer, "full_cache", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	other := claimTestJob(t, ctx, r, tx, second, "peer-control-worker")
	firstBefore := readJobTestRow(t, ctx, r, tx, owner, first.ID)
	secondBefore := readJobTestRow(t, ctx, r, tx, peer, second.ID)
	if _, err := r.GetByID(ctx, tx, peer, first.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("peer read access: %v", err)
	}
	if ok, err := r.Cancel(ctx, tx, peer, first.ID); ok || err != nil {
		t.Fatalf("peer cancel access: %v %v", ok, err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, firstBefore)

	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"missing-claim", func() error {
			return r.MarkFailed(ctx, tx, first.ID, "internal_error", "no ownership")
		}},
		{"wrong-job-and-worker", func() error {
			return r.MarkSucceeded(ctx, tx, first.ID, 100, nil, other)
		}},
		{"two-real-claims", func() error {
			return r.UpdateProgress(ctx, tx, first.ID, 99, claim, other)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, ErrJobOwnership) {
				t.Fatalf("invalid ownership was not rejected: %v", err)
			}
			assertJobTestRowUnchanged(t, ctx, r, tx, firstBefore)
			assertJobTestRowUnchanged(t, ctx, r, tx, secondBefore)
		})
	}
	if err := r.UpdateProgress(ctx, tx, first.ID, 41, claim); err != nil {
		t.Fatalf("legitimate update: %v", err)
	}
	progress := readJobTestRow(t, ctx, r, tx, owner, first.ID)
	if progress.Status != "running" || progress.Progress != 41 || progress.FinishedAt != nil {
		t.Fatalf("legitimate progress missing: %+v", progress)
	}
	if err := r.MarkFailed(ctx, tx, first.ID, "internal_error", "controlled failure", claim); err != nil {
		t.Fatalf("legitimate failure transition: %v", err)
	}
	failed := readJobTestRow(t, ctx, r, tx, owner, first.ID)
	if failed.Status != "failed" || failed.Progress != 41 || failed.FinishedAt == nil || failed.Result != nil ||
		failed.ErrorCode == nil || *failed.ErrorCode != "internal_error" ||
		failed.ErrorMessage == nil || *failed.ErrorMessage != "controlled failure" {
		t.Fatalf("legitimate failure not persisted or previous progress lost: %+v", failed)
	}
	if err := r.CheckClaim(ctx, tx, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("failed terminal row still owns execution: %v", err)
	}
	if err := r.MarkSucceeded(ctx, tx, first.ID, 100, nil, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("old claim could overwrite failed result: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, failed)
	assertJobTestRowUnchanged(t, ctx, r, tx, secondBefore)
	t.Log("two real claims remained isolated; valid owner wrote progress 41 and failure, then lost execution authority")
}
