//go:build integration

package repository

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/repository/testutil"
)

func TestJobLeaseClaimRenewAndFence(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	owner := testutil.SeedUser(t, tx)
	r := NewJobRepository()
	j, err := r.Create(ctx, tx, owner, "full_cache", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for _, ttl := range []time.Duration{0, -time.Second, time.Nanosecond} {
		if _, err := r.ClaimNextWithLease(ctx, tx, "lease-test", []string{j.Type}, ttl); err == nil {
			t.Fatalf("invalid millisecond TTL accepted: %s", ttl)
		}
		assertJobTestRowUnchanged(t, ctx, r, tx, j)
	}
	running, err := r.ClaimNextWithLease(ctx, tx, "lease-test", []string{j.Type}, 600*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if running.ID != j.ID || running.Status != "running" || running.WorkerID == nil || *running.WorkerID != "lease-test" ||
		running.Attempts != 1 || running.StartedAt == nil || running.ExpiresAt == nil || running.ExpiresAt.Sub(*running.StartedAt) != 600*time.Millisecond {
		t.Fatalf("unexpected DB-clock lease: %+v", running)
	}
	claim := JobClaim{ID: j.ID, WorkerID: *running.WorkerID, Attempts: running.Attempts}
	for _, wrong := range []JobClaim{{ID: j.ID, WorkerID: "other", Attempts: 1}, {ID: j.ID, WorkerID: claim.WorkerID, Attempts: 2}, {ID: uuid.New(), WorkerID: claim.WorkerID, Attempts: 1}, {}} {
		if err := r.RenewLease(ctx, tx, wrong, time.Minute); !errors.Is(err, ErrJobOwnership) {
			t.Fatalf("wrong claim renewal: %v", err)
		}
		assertJobTestRowUnchanged(t, ctx, r, tx, running)
	}
	if err := r.RenewLease(ctx, tx, claim, 0); err == nil {
		t.Fatal("invalid renewal TTL accepted")
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, running)
	if err := r.RenewLease(ctx, tx, claim, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	renewed := readJobTestRow(t, ctx, r, tx, owner, j.ID)
	if renewed.ExpiresAt == nil || renewed.ExpiresAt.Sub(*running.StartedAt) != 2*time.Minute {
		t.Fatalf("server renewal wrong: %+v", renewed)
	}
	if err := r.CheckClaim(ctx, tx, claim); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Cancel(ctx, tx, owner, j.ID); !ok || err != nil {
		t.Fatalf("cancel=%v err=%v", ok, err)
	}
	terminal := readJobTestRow(t, ctx, r, tx, owner, j.ID)
	if err := r.RenewLease(ctx, tx, claim, time.Minute); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("terminal renewal: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, r, tx, terminal)
	t.Log("invalid TTL and foreign generations rejected; DB-clock renewal; canceled row unchanged")
}

func TestJobReclaimExpiredStrictBoundaries(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	owner := testutil.SeedUser(t, tx)
	r := NewJobRepository()
	book, source := uuid.New(), uuid.New()
	payload, err := json.Marshal(map[string]string{"book_id": book.String(), "source_id": source.String()})
	if err != nil {
		t.Fatal(err)
	}
	j, err := r.Create(ctx, tx, owner, "full_cache", payload)
	if err != nil {
		t.Fatal(err)
	}
	claim := claimTestJob(t, ctx, r, tx, j, "lease-reclaim")
	if err := r.UpdateProgress(ctx, tx, j.ID, 37, claim); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE jobs SET expires_at=now()-interval '1 millisecond' WHERE id=$1", j.ID); err != nil {
		t.Fatal(err)
	}
	active, err := r.HasActiveFullCache(ctx, tx, owner, book, source)
	if err != nil || !active {
		t.Fatalf("expired row not blocking before reaper: %v %v", active, err)
	}
	insert := func(status, worker, start, expiry string) *Job {
		t.Helper()
		var id uuid.UUID
		// The start/expiry expressions are fixed test literals, not user input.
		stmt := "INSERT INTO jobs(user_id,type,status,worker_id,started_at,expires_at,progress,attempts) VALUES ($1,'full_cache',$2::job_status,NULLIF($3,'')," + start + "," + expiry + ",17,1) RETURNING id"
		if err := tx.QueryRow(ctx, stmt, owner, status, worker).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return readJobTestRow(t, ctx, r, tx, owner, id)
	}
	unowned := insert("running", "", "now()-interval '1 minute'", "NULL")
	legacyOld := insert("running", "legacy", "now()-interval '2 hours 1 millisecond'", "NULL")
	legacyBoundary := insert("running", "legacy", "now()-interval '2 hours'", "NULL")
	legacyRecent := insert("running", "legacy", "now()-interval '1 hour'", "NULL")
	leasedOld := insert("running", "same-host-active", "now()-interval '3 hours'", "now()+interval '1 minute'")
	expiryBoundary := insert("running", "other", "now()-interval '3 hours'", "now()")
	queued := insert("queued", "", "NULL", "now()-interval '1 minute'")
	canceled := insert("canceled", "other", "now()-interval '3 hours'", "now()-interval '1 minute'")
	controls := []*Job{legacyBoundary, legacyRecent, leasedOld, expiryBoundary, queued, canceled}
	if _, err := r.ReclaimExpired(ctx, tx, 0); err == nil {
		t.Fatal("invalid age accepted")
	}
	n, err := r.ReclaimExpired(ctx, tx, DefaultLegacyJobMaxAge)
	if err != nil || n != 3 {
		t.Fatalf("reclaim=%d err=%v; want 3", n, err)
	}
	for _, v := range controls {
		assertJobTestRowUnchanged(t, ctx, r, tx, v)
	}
	for _, id := range []uuid.UUID{j.ID, unowned.ID, legacyOld.ID} {
		got := readJobTestRow(t, ctx, r, tx, owner, id)
		wantProgress := int16(17)
		if id == j.ID {
			wantProgress = 37
		}
		if got.Status != "failed" || got.ErrorCode == nil || *got.ErrorCode != "worker_lease_expired" ||
			got.ErrorMessage == nil || *got.ErrorMessage != "worker lease expired before job completion" || got.FinishedAt == nil || got.Progress != wantProgress || got.Result != nil {
			t.Fatalf("incorrect recovered terminal row: %+v", got)
		}
	}
	active, err = r.HasActiveFullCache(ctx, tx, owner, book, source)
	if err != nil || active {
		t.Fatalf("full_cache lock still active: %v %v", active, err)
	}
	terminal := readJobTestRow(t, ctx, r, tx, owner, j.ID)
	for _, write := range []func() error{
		func() error { return r.CheckClaim(ctx, tx, claim) }, func() error { return r.RenewLease(ctx, tx, claim, time.Minute) },
		func() error { return r.UpdateProgress(ctx, tx, j.ID, 99, claim) }, func() error { return r.MarkSucceeded(ctx, tx, j.ID, 100, nil, claim) },
		func() error { return r.MarkFailed(ctx, tx, j.ID, "late", "late", claim) },
	} {
		if err := write(); !errors.Is(err, ErrJobOwnership) {
			t.Fatalf("reaped claim retained authority: %v", err)
		}
		assertJobTestRowUnchanged(t, ctx, r, tx, terminal)
	}
	if n, err = r.ReclaimExpired(ctx, tx, DefaultLegacyJobMaxAge); err != nil || n != 0 {
		t.Fatalf("repeat reaper=%d %v", n, err)
	}
	t.Log("strict equality and active/terminal controls unchanged; expired+legacy rows failed exactly once; active full_cache released; zombie writes refused")
}
