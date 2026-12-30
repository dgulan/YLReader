//go:build integration

package service

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func TestAUD05_DurableImportReconciliationIntegration(t *testing.T) {
	pool := testutil.TestPool(t)
	userID := seedUserForServiceTest(t, pool)
	root := t.TempDir()
	st, err := storage.NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}

	t.Run("successful import closes pre-import reconcile job atomically", func(t *testing.T) {
		body := "第一章 测试\n这是正文内容用于验证正常导入关闭对账任务。\n"
		tmpPath := filepath.Join(t.TempDir(), "ok.txt")
		if err := os.WriteFile(tmpPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(tmpPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		sum := sha256.Sum256([]byte(body))
		imp := NewImportService(pool, st, nil).WithReconcileDelay(time.Minute)
		res, err := imp.ImportBook(t.Context(), userID, f, int64(len(body)), hex.EncodeToString(sum[:]), "ok.txt", "txt", nil, nil)
		if err != nil || !res.Created {
			t.Fatalf("ImportBook failed: res=%+v err=%v", res, err)
		}
		var pending int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM jobs
			WHERE user_id = $1 AND status IN ('queued','running')
			  AND COALESCE(payload->>'op','') = $2 AND payload->>'book_id' = $3`,
			userID, repository.LocalBookCleanupOp, res.Book.ID.String()).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		if pending != 0 {
			t.Fatalf("expected 0 pending reconcile jobs after committed import, got %d", pending)
		}
	})

	t.Run("uncommitted orphan written after durable intent is reconciled after restart", func(t *testing.T) {
		bookID := uuid.New()
		imp := NewImportService(pool, st, nil).WithReconcileDelay(20 * time.Millisecond)
		jobID, err := imp.createImportReconcileJob(t.Context(), userID, bookID, 20*time.Millisecond)
		if err != nil || jobID == uuid.Nil {
			t.Fatalf("createImportReconcileJob: id=%v err=%v", jobID, err)
		}
		// Simulate files written to storage followed by rolled-back commit and process crash.
		key := chapterStorageKey(bookID, 0)
		if err := st.Put(t.Context(), key, strings.NewReader("orphan chapter text"), int64(len("orphan chapter text"))); err != nil {
			t.Fatal(err)
		}
		if ok, err := st.Exists(t.Context(), key); err != nil || !ok {
			t.Fatalf("expected orphan file to exist: ok=%v err=%v", ok, err)
		}

		// Fresh WorkerPool (simulating process restart) picks up the durable reconcile job.
		time.Sleep(40 * time.Millisecond)
		wp := NewWorkerPool(pool, 1, nil)
		contentSvc := NewContentService(pool, nil, nil, nil, st, nil)
		jobSvc := NewJobService(pool, contentSvc, wp, nil)
		wp.SetExecuteFunc(jobSvc.ExecuteJob)
		wp.Start(t.Context())
		defer wp.Shutdown(t.Context())
		jobSvc.Notify()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			status, err := repository.NewJobRepository().GetStatus(t.Context(), pool, jobID)
			if err == nil && status == "succeeded" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		status, err := repository.NewJobRepository().GetStatus(t.Context(), pool, jobID)
		if err != nil || status != "succeeded" {
			t.Fatalf("reconcile job status=%q err=%v, want succeeded", status, err)
		}
		if ok, err := st.Exists(t.Context(), key); err != nil || ok {
			t.Fatalf("expected orphan file removed after reconciliation: ok=%v err=%v", ok, err)
		}
	})

	t.Run("committed book files are retained if reconcile job ever executes", func(t *testing.T) {
		body := "第一章 保留测试\n这是已提交本地书的正文。\n"
		tmpPath := filepath.Join(t.TempDir(), "keep.txt")
		if err := os.WriteFile(tmpPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(tmpPath)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		sum := sha256.Sum256([]byte(body))
		imp := NewImportService(pool, st, nil)
		res, err := imp.ImportBook(t.Context(), userID, f, int64(len(body)), hex.EncodeToString(sum[:]), "keep.txt", "txt", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Enqueue a reconcile job targeting the committed book (simulates uncertain EOF after real commit).
		jobID, err := imp.createImportReconcileJob(t.Context(), userID, res.Book.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		wp := NewWorkerPool(pool, 1, nil)
		contentSvc := NewContentService(pool, nil, nil, nil, st, nil)
		jobSvc := NewJobService(pool, contentSvc, wp, nil)
		wp.SetExecuteFunc(jobSvc.ExecuteJob)
		wp.Start(t.Context())
		defer wp.Shutdown(t.Context())
		jobSvc.Notify()

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			status, err := repository.NewJobRepository().GetStatus(t.Context(), pool, jobID)
			if err == nil && status == "succeeded" {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		status, err := repository.NewJobRepository().GetStatus(t.Context(), pool, jobID)
		if err != nil || status != "succeeded" {
			t.Fatalf("committed book reconcile job status=%q err=%v, want succeeded", status, err)
		}
		if ok, err := st.Exists(t.Context(), chapterStorageKey(res.Book.ID, 0)); err != nil || !ok {
			t.Fatalf("committed book chapter must be retained: ok=%v err=%v", ok, err)
		}
	})
}
