package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"yreader/backend/internal/repository"
)

type reconcileBookRow struct {
	bookID uuid.UUID
	userID uuid.UUID
	err    error
}

func (r reconcileBookRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	// books.Get scans 20 columns: id, user_id, book_type, ...
	*(dest[0].(*uuid.UUID)) = r.bookID
	*(dest[1].(*uuid.UUID)) = r.userID
	return nil
}

type reconcileTestPool struct {
	cleanupPool
	bookRowErr      error
	insertedSQL     string
	insertedType    string
	insertedPayload json.RawMessage
}

type reconcileJobInsertRow struct {
	id     uuid.UUID
	userID uuid.UUID
}

func (r reconcileJobInsertRow) Scan(dest ...any) error {
	*(dest[0].(*uuid.UUID)) = r.id
	*(dest[1].(*uuid.UUID)) = r.userID
	return nil
}

func (p *reconcileTestPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "INSERT INTO jobs") {
		p.insertedSQL = sql
		if len(args) >= 3 {
			if t, ok := args[1].(string); ok {
				p.insertedType = t
			}
			if raw, ok := args[2].(json.RawMessage); ok {
				p.insertedPayload = append(json.RawMessage(nil), raw...)
			}
		}
		return reconcileJobInsertRow{id: uuid.New(), userID: args[0].(uuid.UUID)}
	}
	return reconcileBookRow{bookID: uuid.New(), userID: uuid.New(), err: p.bookRowErr}
}

func TestAUD05_UncertainCommitSchedulesReconcileJobWithoutDeletingFiles(t *testing.T) {
	pool := &reconcileTestPool{bookRowErr: pgx.ErrNoRows}
	st := &failingDeleteStorage{}
	notified := false
	svc := &ImportService{
		pool:       pool,
		books:      repository.NewBookRepository(),
		jobs:       repository.NewJobRepository(),
		storage:    st,
		notifyJobs: func() { notified = true },
	}
	uid, bid := uuid.New(), uuid.New()
	svc.handleCommitError(context.Background(), uid, bid, errors.New("unexpected EOF during commit"))

	if len(st.deleted) != 0 {
		t.Fatalf("uncertain commit must not delete files immediately, deleted=%v", st.deleted)
	}
	if pool.insertedType != "full_cache" || !strings.Contains(string(pool.insertedPayload), `"reconcile":true`) || !strings.Contains(string(pool.insertedPayload), bid.String()) {
		t.Fatalf("expected durable reconcile job enqueue, got type=%q payload=%s", pool.insertedType, pool.insertedPayload)
	}
	if !notified {
		t.Fatal("expected job worker notification after scheduling reconciliation")
	}
}

func TestAUD05_ReconcileRetainsFilesWhenBookRowExists(t *testing.T) {
	bookID := uuid.New()
	userID := uuid.New()
	prefix := "local/" + bookID.String() + "/"
	rawPayload, _ := json.Marshal(map[string]any{
		"op":        repository.LocalBookCleanupOp,
		"book_id":   bookID.String(),
		"prefix":    prefix,
		"reconcile": true,
	})
	st := &failingDeleteStorage{}
	pool := &reconcileTestPool{bookRowErr: nil} // books.Get succeeds -> commit actually landed!
	jobID := uuid.New()
	x := &jobExecution{
		pool:  NewWorkerPool(nil, 1, nil),
		job:   &repository.Job{ID: jobID, UserID: userID, Type: "full_cache", Payload: rawPayload},
		claim: repository.JobClaim{ID: jobID, WorkerID: "w-reconcile", Attempts: 1},
	}
	svc := &JobService{
		pool:    pool,
		jobs:    repository.NewJobRepository(),
		books:   repository.NewBookRepository(),
		content: &ContentService{storage: st},
	}
	if err := svc.executeFullCache(context.Background(), x, 0); err != nil {
		t.Fatalf("executeFullCache reconcile retain: %v", err)
	}
	if len(st.deleted) != 0 {
		t.Fatalf("committed book files must be retained, deleted=%v", st.deleted)
	}
	if !pool.committed || !strings.Contains(pool.sql, "status = 'succeeded'") {
		t.Fatalf("expected reconcile job to finish succeeded, committed=%v sql=%s", pool.committed, pool.sql)
	}
}

func TestAUD05_ReconcileDeletesOrphanFilesWhenBookRowAbsent(t *testing.T) {
	bookID := uuid.New()
	userID := uuid.New()
	prefix := "local/" + bookID.String() + "/"
	rawPayload, _ := json.Marshal(map[string]any{
		"op":        repository.LocalBookCleanupOp,
		"book_id":   bookID.String(),
		"prefix":    prefix,
		"reconcile": true,
	})
	st := &failingDeleteStorage{}
	pool := &reconcileTestPool{bookRowErr: pgx.ErrNoRows} // books.Get -> ErrNotFound (uncommitted)
	jobID := uuid.New()
	x := &jobExecution{
		pool:  NewWorkerPool(nil, 1, nil),
		job:   &repository.Job{ID: jobID, UserID: userID, Type: "full_cache", Payload: rawPayload},
		claim: repository.JobClaim{ID: jobID, WorkerID: "w-reconcile", Attempts: 1},
	}
	svc := &JobService{
		pool:    pool,
		jobs:    repository.NewJobRepository(),
		books:   repository.NewBookRepository(),
		content: &ContentService{storage: st},
	}
	if err := svc.executeFullCache(context.Background(), x, 0); err != nil {
		t.Fatalf("executeFullCache reconcile delete: %v", err)
	}
	if len(st.deleted) != 1 || st.deleted[0] != prefix {
		t.Fatalf("expected orphan prefix deletion %q, got %v", prefix, st.deleted)
	}
	if !pool.committed || !strings.Contains(pool.sql, "status = 'succeeded'") {
		t.Fatalf("expected reconcile job to finish succeeded, committed=%v sql=%s", pool.committed, pool.sql)
	}
}

func TestAUD05_ReconcileRequeuesWhenDatabaseLookupFails(t *testing.T) {
	bookID := uuid.New()
	userID := uuid.New()
	prefix := "local/" + bookID.String() + "/"
	rawPayload, _ := json.Marshal(map[string]any{
		"op":        repository.LocalBookCleanupOp,
		"book_id":   bookID.String(),
		"prefix":    prefix,
		"reconcile": true,
	})
	st := &failingDeleteStorage{}
	pool := &reconcileTestPool{bookRowErr: errors.New("db connection reset")}
	jobID := uuid.New()
	x := &jobExecution{
		pool:  NewWorkerPool(nil, 1, nil),
		job:   &repository.Job{ID: jobID, UserID: userID, Type: "full_cache", Payload: rawPayload},
		claim: repository.JobClaim{ID: jobID, WorkerID: "w-reconcile", Attempts: 1},
	}
	svc := &JobService{
		pool:    pool,
		jobs:    repository.NewJobRepository(),
		books:   repository.NewBookRepository(),
		content: &ContentService{storage: st},
	}
	if err := svc.executeFullCache(context.Background(), x, 0); err != nil {
		t.Fatalf("executeFullCache reconcile db error: %v", err)
	}
	if len(st.deleted) != 0 {
		t.Fatalf("db lookup failure must not delete files, deleted=%v", st.deleted)
	}
	if !pool.committed || !strings.Contains(pool.sql, "SET status = 'queued'") {
		t.Fatalf("expected reconcile job requeue, committed=%v sql=%s", pool.committed, pool.sql)
	}
	_ = time.Second
}
