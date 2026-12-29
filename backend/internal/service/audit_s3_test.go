package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/repository"
)

func TestAuditS3IsLocalBookCleanupJob(t *testing.T) {
	cleanupJob := &repository.Job{
		Type:    "full_cache",
		Payload: json.RawMessage(`{"op":"cleanup_local_book","book_id":"00000000-0000-0000-0000-000000000001"}`),
	}
	if !isLocalBookCleanupJob(cleanupJob) {
		t.Fatal("expected cleanup_local_book full_cache job to be recognized")
	}
	regularJob := &repository.Job{
		Type:    "full_cache",
		Payload: json.RawMessage(`{"book_id":"00000000-0000-0000-0000-000000000001"}`),
	}
	if isLocalBookCleanupJob(regularJob) {
		t.Fatal("regular full_cache job must not be recognized as cleanup")
	}
}

func TestAuditS3TOCRenameSyncsBookmarkTitles(t *testing.T) {
	idx0, idx1 := int32(0), int32(1)
	old := []*repository.Chapter{
		{ChapterIndex: &idx0, URL: "https://example.com/c1", Title: "第10章 旧名"},
		{ChapterIndex: &idx1, URL: "https://example.com/c2", Title: "第11章 原名"},
	}

	t.Run("rename only updates matching bookmark titles", func(t *testing.T) {
		next := []repository.Chapter{
			{ChapterIndex: &idx0, URL: "https://example.com/c1", Title: "第11章 新名"},
			{ChapterIndex: &idx1, URL: "https://example.com/c2", Title: "第12章 原名"},
		}
		pos, err := planTOCPositions(old, next)
		if err != nil {
			t.Fatal(err)
		}
		bMatch := &repository.Bookmark{ID: uuid.New(), ChapterIndex: 0, CharOffset: 10, ChapterTitle: "第10章 旧名"}
		bCustom := &repository.Bookmark{ID: uuid.New(), ChapterIndex: 1, CharOffset: 20, ChapterTitle: "用户自定标题"}
		moves := pos.relabelBookmarks(old, []*repository.Bookmark{bMatch, bCustom})
		if len(moves) != 1 || moves[0].ID != bMatch.ID || moves[0].NewTitle == nil || *moves[0].NewTitle != "第11章 新名" {
			t.Fatalf("unexpected relabel moves: %+v", moves)
		}
	})

	t.Run("move plus rename carries NewTitle", func(t *testing.T) {
		next := []repository.Chapter{
			{ChapterIndex: &idx0, URL: "https://example.com/c2", Title: "第11章 原名"},
			{ChapterIndex: &idx1, URL: "https://example.com/c1", Title: "第11章 移动后新名"},
		}
		pos, err := planTOCPositions(old, next)
		if err != nil {
			t.Fatal(err)
		}
		b := &repository.Bookmark{ID: uuid.New(), ChapterIndex: 0, CharOffset: 5, ChapterTitle: "第10章 旧名"}
		refs := repository.TOCReferences{
			Progress:  &repository.ReadingProgress{ChapterIndex: 0, ChapterTitle: "第10章 旧名"},
			Bookmarks: []*repository.Bookmark{b},
		}
		_, moves, err := pos.relocate(refs)
		if err != nil {
			t.Fatal(err)
		}
		if len(moves) != 1 || moves[0].To != 1 || moves[0].NewTitle == nil || *moves[0].NewTitle != "第11章 移动后新名" {
			t.Fatalf("expected moved bookmark with updated title, got %+v", moves)
		}
	})
}

type auditS3HealthStore struct {
	calls int
}

func (s *auditS3HealthStore) RecordSuccess(context.Context, uuid.UUID, uuid.UUID, int32) error {
	s.calls++
	return nil
}

func (s *auditS3HealthStore) RecordFailure(context.Context, uuid.UUID, uuid.UUID, string, string, string, time.Duration) error {
	s.calls++
	return nil
}

func TestAuditS3JobHealthStoreDistinguishesSkippedFromSucceeded(t *testing.T) {
	canceled, cancel := context.WithCancelCause(context.Background())
	cancel(errJobWindowExpired)
	backing := &auditS3HealthStore{}
	svc, obs := scopedJobHealth(canceled, NewSourceHealthServiceWithStore(backing, nil))
	svc.RecordSuccess(uuid.New(), uuid.New(), 10*time.Millisecond)
	if backing.calls != 0 {
		t.Fatalf("expected canceled health write to be skipped, got %d calls", backing.calls)
	}
	if obs.attempted || obs.succeeded || obs.uncertain {
		t.Fatalf("unexpected observation flags: attempted=%v succeeded=%v uncertain=%v", obs.attempted, obs.succeeded, obs.uncertain)
	}
}

type auditS3FailingStorage struct{}

func (auditS3FailingStorage) Put(context.Context, string, io.Reader, int64) error { return nil }
func (auditS3FailingStorage) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not implemented")
}
func (auditS3FailingStorage) Delete(context.Context, string) error { return nil }
func (auditS3FailingStorage) DeletePrefix(context.Context, string) error {
	return errors.New("disk I/O error")
}
func (auditS3FailingStorage) Exists(context.Context, string) (bool, error) { return true, nil }

type auditS3JobInsertPool struct {
	insertedPayload json.RawMessage
	insertedType    string
}

type auditS3Row struct{ fn func(...any) error }

func (r auditS3Row) Scan(dest ...any) error { return r.fn(dest...) }

func (p *auditS3JobInsertPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("OK"), nil
}
func (p *auditS3JobInsertPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, nil
}
func (p *auditS3JobInsertPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := ctx.Err(); err != nil {
		return auditS3Row{fn: func(...any) error { return err }}
	}
	if strings.Contains(sql, "INSERT INTO jobs") && len(args) >= 3 {
		p.insertedType, _ = args[1].(string)
		p.insertedPayload, _ = args[2].(json.RawMessage)
	}
	return auditS3Row{fn: func(dest ...any) error {
		return nil
	}}
}
func (p *auditS3JobInsertPool) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("unused")
}

func TestAuditS3ImportCleanupFailurePersistsCleanupJob(t *testing.T) {
	pool := &auditS3JobInsertPool{}
	notified := false
	imp := &ImportService{
		pool:       pool,
		jobs:       repository.NewJobRepository(),
		storage:    auditS3FailingStorage{},
		notifyJobs: func() { notified = true },
	}
	uid, bid := uuid.New(), uuid.New()
	imp.cleanupBook(uid, bid)
	if !notified {
		t.Fatal("expected worker pool notification after persisting cleanup job")
	}
	if pool.insertedType != "full_cache" || !strings.Contains(string(pool.insertedPayload), repository.LocalBookCleanupOp) || !strings.Contains(string(pool.insertedPayload), bid.String()) {
		t.Fatalf("unexpected persisted cleanup job: type=%q payload=%s", pool.insertedType, string(pool.insertedPayload))
	}
}

type timeoutCleanupStorage struct{ auditS3FailingStorage }

func (timeoutCleanupStorage) DeletePrefix(ctx context.Context, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestCleanupEnqueuesAfterDeleteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := &auditS3JobInsertPool{}
		notices := 0
		svc := ImportService{pool: pool, storage: timeoutCleanupStorage{}, notifyJobs: func() { notices++ }}
		id := uuid.New()
		svc.cleanupBook(uuid.New(), id)
		if notices != 1 || !strings.Contains(string(pool.insertedPayload), "local/"+id.String()+"/") {
			t.Fatalf("cleanup after timeout: notices=%d payload=%s", notices, pool.insertedPayload)
		}
	})
}

func TestV2WorkerLeaseDefaults(t *testing.T) {
	a, b := NewWorkerPool(nil, 1, nil), NewWorkerPool(nil, 1, nil)
	if _, err := uuid.Parse(a.workerID); err != nil || a.workerID == b.workerID {
		t.Fatal("expected independent worker UUIDs")
	}
	if a.leaseTTL != 2*time.Minute || a.reaperInterval != time.Minute || repository.DefaultLegacyJobMaxAge != 2*time.Hour {
		t.Fatal("lease defaults changed: check architecture section 6.2.3")
	}
}
