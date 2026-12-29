package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
)

func TestValidateHTTPURLMatchesBackupHostnameRequirement(t *testing.T) {
	valid := []string{
		"http://example.com/book/1",
		"https://example.com:8443/book/1",
		"http://127.0.0.1:8080/book/1",
		"http://[::1]:8080/book/1",
	}
	for _, raw := range valid {
		if err := validateHTTPURL(raw); err != nil {
			t.Errorf("validateHTTPURL(%q) = %v, want nil", raw, err)
		}
	}
	invalid := []string{
		"",
		"ftp://example.com/book",
		"http://:8080/book",
		"https://:/book",
		"http://example.com:/book",
		"http://example.com:0/book",
		"http://example.com:70000/book",
		"http://example.com:abc/book",
		"http:///book",
	}
	for _, raw := range invalid {
		if err := validateHTTPURL(raw); !errors.Is(err, repository.ErrInvalidArgument) {
			t.Errorf("validateHTTPURL(%q) = %v, want ErrInvalidArgument", raw, err)
		}
	}
}

type failingDeleteStorage struct {
	storage.Provider
	err     error
	deleted []string
}

func (f *failingDeleteStorage) DeletePrefix(_ context.Context, prefix string) error {
	f.deleted = append(f.deleted, prefix)
	return f.err
}

type cleanupTx struct {
	pgx.Tx
	pool *cleanupPool
}

func (t cleanupTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := ctx.Err(); err != nil {
		return pgconn.CommandTag{}, err
	}
	t.pool.sql = sql
	t.pool.args = append([]any(nil), args...)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}
func (t cleanupTx) Commit(ctx context.Context) error {
	t.pool.committed = ctx.Err() == nil
	return ctx.Err()
}
func (cleanupTx) Rollback(context.Context) error { return pgx.ErrTxClosed }

type cleanupPool struct {
	failingProbePool
	sql       string
	args      []any
	committed bool
}

func (p *cleanupPool) Begin(ctx context.Context) (pgx.Tx, error) {
	return cleanupTx{pool: p}, ctx.Err()
}

func TestLocalBookCleanupJobRequeuesOnStorageErrorAndSucceedsOnRetry(t *testing.T) {
	bookID := uuid.New()
	prefix := "local/" + bookID.String() + "/"
	rawPayload, _ := json.Marshal(map[string]any{
		"op":      repository.LocalBookCleanupOp,
		"book_id": bookID.String(),
		"prefix":  prefix,
	})

	t.Run("requeues on transient storage error", func(t *testing.T) {
		st := &failingDeleteStorage{err: errors.New("disk I/O error")}
		pool := &cleanupPool{failingProbePool: failingProbePool{err: errors.New("unexpected query")}}
		jobID := uuid.New()
		x := &jobExecution{
			pool: NewWorkerPool(nil, 1, nil),
			job:  &repository.Job{ID: jobID, Type: "full_cache", Payload: rawPayload},
			claim: repository.JobClaim{
				ID:       jobID,
				WorkerID: uuid.NewString(),
				Attempts: 1,
			},
		}
		svc := &JobService{
			pool:    pool,
			jobs:    repository.NewJobRepository(),
			content: &ContentService{storage: st},
		}
		if err := svc.executeFullCache(t.Context(), x, 0); err != nil {
			t.Fatalf("executeFullCache returned error: %v", err)
		}
		if len(st.deleted) != 1 || st.deleted[0] != prefix {
			t.Fatalf("deleted prefixes = %v, want [%s]", st.deleted, prefix)
		}
		if !pool.committed || !strings.Contains(pool.sql, "SET status = 'queued'") || pool.args[1] != "storage_cleanup_pending" {
			t.Fatalf("expected requeue update, got committed=%v sql=%q args=%v", pool.committed, pool.sql, pool.args)
		}
	})

	t.Run("marks succeeded when retry removes prefix", func(t *testing.T) {
		st := &failingDeleteStorage{}
		pool := &cleanupPool{failingProbePool: failingProbePool{err: errors.New("unexpected query")}}
		jobID := uuid.New()
		x := &jobExecution{
			pool: NewWorkerPool(nil, 1, nil),
			job:  &repository.Job{ID: jobID, Type: "full_cache", Payload: rawPayload},
			claim: repository.JobClaim{
				ID:       jobID,
				WorkerID: uuid.NewString(),
				Attempts: 2,
			},
		}
		svc := &JobService{
			pool:    pool,
			jobs:    repository.NewJobRepository(),
			content: &ContentService{storage: st},
		}
		if err := svc.executeFullCache(t.Context(), x, 0); err != nil {
			t.Fatalf("executeFullCache returned error: %v", err)
		}
		if len(st.deleted) != 1 || st.deleted[0] != prefix {
			t.Fatalf("deleted prefixes = %v, want [%s]", st.deleted, prefix)
		}
		if !pool.committed || !strings.Contains(pool.sql, "SET status = 'succeeded'") {
			t.Fatalf("expected succeeded update, got committed=%v sql=%q", pool.committed, pool.sql)
		}
	})

	t.Run("rejects mismatched prefix", func(t *testing.T) {
		badPayload, _ := json.Marshal(map[string]any{
			"op":      repository.LocalBookCleanupOp,
			"book_id": bookID.String(),
			"prefix":  "local/",
		})
		st := &failingDeleteStorage{}
		pool := &cleanupPool{failingProbePool: failingProbePool{err: errors.New("unexpected query")}}
		jobID := uuid.New()
		x := &jobExecution{
			pool:  NewWorkerPool(nil, 1, nil),
			job:   &repository.Job{ID: jobID, Type: "full_cache", Payload: badPayload},
			claim: repository.JobClaim{ID: jobID, WorkerID: uuid.NewString(), Attempts: 1},
		}
		svc := &JobService{
			pool:    pool,
			jobs:    repository.NewJobRepository(),
			content: &ContentService{storage: st},
		}
		if err := svc.executeFullCache(t.Context(), x, 0); err != nil {
			t.Fatalf("executeFullCache returned error: %v", err)
		}
		if len(st.deleted) != 0 {
			t.Fatalf("mismatched prefix triggered storage delete: %v", st.deleted)
		}
		if !pool.committed || !strings.Contains(pool.sql, "SET status = 'failed'") {
			t.Fatalf("expected failed update for invalid prefix, got committed=%v sql=%q", pool.committed, pool.sql)
		}
	})
}

func TestProgressConflictErrorUnwrapsVersionConflict(t *testing.T) {
	cur := &repository.ReadingProgress{BookID: uuid.New(), Version: 5, ChapterIndex: 3}
	err := &ProgressConflictError{Current: cur}
	if !errors.Is(err, repository.ErrVersionConflict) {
		t.Fatal("ProgressConflictError must unwrap to repository.ErrVersionConflict")
	}
	var got *ProgressConflictError
	if !errors.As(err, &got) || got.Current != cur {
		t.Fatal("ProgressConflictError failed errors.As extraction")
	}
}
