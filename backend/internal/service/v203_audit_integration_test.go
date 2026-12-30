//go:build integration

package service

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func TestNEW03_ImportAbortsWhenReconcileJobClaimedOrReclaimed(t *testing.T) {
	pool := testutil.TestPool(t)
	userID := seedUserForServiceTest(t, pool)
	root := t.TempDir()
	st, err := storage.NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	imp := NewImportService(pool, st, nil)
	src, err := imp.localSource.EnsureLocalSource(t.Context(), userID)
	if err != nil {
		t.Fatalf("EnsureLocalSource: %v", err)
	}

	t.Run("reconcile job already claimed and executed rolls back import", func(t *testing.T) {
		bookID := uuid.New()
		jobID, err := imp.createImportReconcileJob(t.Context(), userID, bookID, 0)
		if err != nil {
			t.Fatalf("createImportReconcileJob: %v", err)
		}
		key := chapterStorageKey(bookID, 0)
		if err := st.Put(t.Context(), key, strings.NewReader("chapter body"), int64(len("chapter body"))); err != nil {
			t.Fatal(err)
		}
		// Simulate worker claiming and executing reconciliation before import commits.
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
			time.Sleep(20 * time.Millisecond)
		}
		if ok, _ := st.Exists(t.Context(), key); ok {
			t.Fatalf("expected worker to remove orphan chapter file")
		}

		// Now attempt importTxWithReconcile after worker already ran: must fail and leave 0 book rows!
		hash := strings.Repeat("a", 64)
		book := &repository.Book{
			ID:               bookID,
			UserID:           userID,
			BookType:         repository.BookTypeLocal,
			NormalizedName:   "race-book-" + bookID.String()[:8],
			NormalizedAuthor: "author",
			Name:             "Race Book",
			Author:           "Author",
			Status:           repository.BookStatusUnknown,
			ActiveSourceID:   &src.ID,
			ActiveBookURL:    ptrStr(localBookURL(bookID)),
			FileHash:         &hash,
		}
		toc, readable, latest := buildLocalTOC(bookID, src.ID, []parsedChapter{{Title: "第一章", Content: "chapter body"}})
		err = imp.importTxWithReconcile(t.Context(), userID, src, book, toc, readable, latest, jobID)
		if !errors.Is(err, ErrImportReconcileClaimed) {
			t.Fatalf("expected ErrImportReconcileClaimed, got %v", err)
		}
		var count int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM books WHERE id = $1`, bookID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("expected 0 books committed after claimed reconcile job, got %d", count)
		}
	})

	t.Run("reclaimed queued job with attempts>0 still aborts import", func(t *testing.T) {
		bookID := uuid.New()
		jobID, err := imp.createImportReconcileJob(t.Context(), userID, bookID, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Simulate a prior worker attempt that was reclaimed back to queued (attempts = 1).
		if _, err := pool.Exec(t.Context(), `UPDATE jobs SET status = 'queued', attempts = 1, worker_id = NULL WHERE id = $1`, jobID); err != nil {
			t.Fatal(err)
		}
		hash := strings.Repeat("b", 64)
		book := &repository.Book{
			ID:               bookID,
			UserID:           userID,
			BookType:         repository.BookTypeLocal,
			NormalizedName:   "reclaimed-book-" + bookID.String()[:8],
			NormalizedAuthor: "author",
			Name:             "Reclaimed Book",
			Author:           "Author",
			Status:           repository.BookStatusUnknown,
			ActiveSourceID:   &src.ID,
			ActiveBookURL:    ptrStr(localBookURL(bookID)),
			FileHash:         &hash,
		}
		toc, readable, latest := buildLocalTOC(bookID, src.ID, []parsedChapter{{Title: "第一章", Content: "body"}})
		err = imp.importTxWithReconcile(t.Context(), userID, src, book, toc, readable, latest, jobID)
		if !errors.Is(err, ErrImportReconcileClaimed) {
			t.Fatalf("expected ErrImportReconcileClaimed for attempts>0 job, got %v", err)
		}
		var count int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM books WHERE id = $1`, bookID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("expected 0 books committed, got %d", count)
		}
	})
}

func TestNEW04_ConcurrentRevokeSelfIsIdempotentWhileRevokeRemainsStrict(t *testing.T) {
	pool := testutil.TestPool(t)
	userID := seedUserForServiceTest(t, pool)
	sessions, err := NewBrowserSessions(pool, 14)
	if err != nil {
		t.Fatalf("NewBrowserSessions: %v", err)
	}
	// Seed a valid active browser session directly for userID.
	sessionID := uuid.New()
	otherSessionID := uuid.New()
	secretHash1 := bytes.Repeat([]byte{1}, 32)
	secretHash2 := bytes.Repeat([]byte{2}, 32)
	for _, row := range []struct {
		id   uuid.UUID
		hash []byte
	}{
		{sessionID, secretHash1},
		{otherSessionID, secretHash2},
	} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO browser_sessions (id, user_id, secret_hash, persistent, expires_at)
			VALUES ($1, $2, $3, false, now() + interval '1 hour')`, row.id, userID, row.hash); err != nil {
			t.Fatalf("seed browser_session: %v", err)
		}
	}

	principal := BrowserPrincipal{UserID: userID, DeviceSessionID: sessionID}
	// Hold user row lock in a separate tx so both concurrent RevokeSelf calls contend identically.
	blocker, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(t.Context(), `SELECT id FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		_ = blocker.Rollback(t.Context())
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = sessions.RevokeSelf(t.Context(), principal)
		}(i)
	}
	time.Sleep(50 * time.Millisecond)
	_ = blocker.Rollback(t.Context())
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent RevokeSelf #%d returned error %v, want nil (idempotent 204)", i, e)
		}
	}

	// Revoke (revoking another device) with the now-revoked session MUST still fail with ErrUnauthorized!
	if err := sessions.Revoke(t.Context(), principal, otherSessionID); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected Revoke from already-revoked session to return ErrUnauthorized, got %v", err)
	}
	// Verify otherSessionID was NOT touched.
	var revoked bool
	if err := pool.QueryRow(t.Context(), `SELECT revoked_at IS NOT NULL FROM browser_sessions WHERE id = $1`, otherSessionID).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	if revoked {
		t.Fatalf("otherSessionID must remain active")
	}
}

func TestNEW08_ExhaustedCleanupJobRollsOverAndUnblocksBackup(t *testing.T) {
	pool := testutil.TestPool(t)
	userID := seedUserForServiceTest(t, pool)
	root := t.TempDir()
	st, err := storage.NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	bookID := uuid.New()
	key := chapterStorageKey(bookID, 0)
	if err := st.Put(t.Context(), key, strings.NewReader("stale orphan"), int64(len("stale orphan"))); err != nil {
		t.Fatal(err)
	}

	imp := NewImportService(pool, st, nil)
	oldJobID, err := imp.createImportReconcileJob(t.Context(), userID, bookID, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Exhaust attempts counter to 32767.
	if _, err := pool.Exec(t.Context(), `UPDATE jobs SET attempts = 32767, status = 'queued', expires_at = NULL WHERE id = $1`, oldJobID); err != nil {
		t.Fatal(err)
	}

	jobsRepo := repository.NewJobRepository()
	// Confirm ClaimNextWithLease cannot claim the exhausted job directly.
	if _, err := jobsRepo.ClaimNextWithLease(t.Context(), pool, "w-test", []string{"full_cache"}, time.Minute); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("expected ErrNotFound before rollover, got %v", err)
	}

	countBlocking := func() int64 {
		var n int64
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM public.jobs
			WHERE user_id = $1
			  AND type = 'full_cache'
			  AND COALESCE(payload->>'op', '') = 'cleanup_local_book'
			  AND status <> 'succeeded'
			  AND NOT (
			      status = 'failed'
			      AND error_code = 'attempts_exhausted_superseded'
			      AND EXISTS (
			          SELECT 1 FROM public.jobs succ
			          WHERE succ.id::text = jobs.result->>'superseded_by'
			            AND succ.type = 'full_cache'
			            AND COALESCE(succ.payload->>'op', '') = 'cleanup_local_book'
			      )
			  )`, userID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countBlocking(); n != 1 {
		t.Fatalf("expected 1 blocking cleanup job before rollover, got %d", n)
	}

	// Run WorkerPool rollover + execution.
	wp := NewWorkerPool(pool, 1, nil)
	contentSvc := NewContentService(pool, nil, nil, nil, st, nil)
	jobSvc := NewJobService(pool, contentSvc, wp, nil)
	wp.SetExecuteFunc(jobSvc.ExecuteJob)
	wp.Start(t.Context())
	defer wp.Shutdown(t.Context())

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if countBlocking() == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if n := countBlocking(); n != 0 {
		t.Fatalf("expected 0 blocking cleanup jobs after rollover & execution, got %d", n)
	}
	if ok, _ := st.Exists(t.Context(), key); ok {
		t.Fatalf("expected orphan file deleted by rolled-over successor")
	}

	// Verify old job audit record is preserved with superseded_by pointing to succeeded successor.
	var oldStatus, oldCode, succID string
	if err := pool.QueryRow(t.Context(), `SELECT status, COALESCE(error_code,''), COALESCE(result->>'superseded_by','') FROM jobs WHERE id = $1`, oldJobID).
		Scan(&oldStatus, &oldCode, &succID); err != nil {
		t.Fatal(err)
	}
	if oldStatus != "failed" || oldCode != repository.ExhaustedCleanupSupersededCode || succID == "" {
		t.Fatalf("unexpected audit row: status=%q code=%q succID=%q", oldStatus, oldCode, succID)
	}
	var succStatus string
	if err := pool.QueryRow(t.Context(), `SELECT status FROM jobs WHERE id = $1`, succID).Scan(&succStatus); err != nil {
		t.Fatal(err)
	}
	if succStatus != "succeeded" {
		t.Fatalf("expected successor status=succeeded, got %q", succStatus)
	}
}

func TestNEW09_BatchBookmarkRelocationPreservesAllAndRejectsCollisions(t *testing.T) {
	pool := testutil.TestPool(t)
	userID := seedUserForServiceTest(t, pool)
	sources := repository.NewSourceRepository()
	books := repository.NewBookRepository()
	chapters := repository.NewChapterRepository()
	mappings := repository.NewMappingRepository()
	bookmarks := repository.NewBookmarkRepository()

	srcA := &repository.BookSource{UserID: userID, BookSourceName: "SourceA", BookSourceURL: "https://src-a.example", Enabled: true}
	srcB := &repository.BookSource{UserID: userID, BookSourceName: "SourceB", BookSourceURL: "https://src-b.example", Enabled: true}
	if err := sources.Create(t.Context(), pool, srcA); err != nil {
		t.Fatal(err)
	}
	if err := sources.Create(t.Context(), pool, srcB); err != nil {
		t.Fatal(err)
	}

	book := &repository.Book{
		ID:               uuid.New(),
		UserID:           userID,
		BookType:         repository.BookTypeOnline,
		NormalizedName:   "batch-bm-" + uuid.NewString()[:8],
		NormalizedAuthor: "author",
		Name:             "Batch Bookmarks",
		Author:           "Author",
		Status:           repository.BookStatusUnknown,
		ActiveSourceID:   &srcA.ID,
		ActiveBookURL:    ptrStr("https://src-a.example/book/1"),
		TotalChapters:    30,
	}
	if err := books.Create(t.Context(), pool, book); err != nil {
		t.Fatal(err)
	}

	tocA := make([]repository.Chapter, 30)
	tocB := make([]repository.Chapter, 30)
	for i := 0; i < 30; i++ {
		idx := int32(i)
		title := fmt.Sprintf("第%d章 标题%d", i+1, i+1)
		tocA[i] = repository.Chapter{
			BookID: book.ID, SourceID: srcA.ID, ChapterIndex: &idx, SortOrder: idx,
			Title: title, NormalizedTitle: fmt.Sprintf("n:%d:", i+1),
			URL: fmt.Sprintf("https://src-a.example/c/%d", i), URLHash: sha256Hex(fmt.Sprintf("a:%d", i)),
		}
		// Shift target source by +1 chapter offset (wrap last to 0) to verify relocation!
		bTitle := fmt.Sprintf("第%d章 标题%d", ((i+1)%30)+1, ((i+1)%30)+1)
		bNum := ((i + 1) % 30) + 1
		tocB[i] = repository.Chapter{
			BookID: book.ID, SourceID: srcB.ID, ChapterIndex: &idx, SortOrder: idx,
			Title: bTitle, NormalizedTitle: fmt.Sprintf("n:%d:", bNum),
			URL: fmt.Sprintf("https://src-b.example/c/%d", i), URLHash: sha256Hex(fmt.Sprintf("b:%d", i)),
		}
	}
	if _, err := chapters.ReplaceTOC(t.Context(), pool, userID, book.ID, srcA.ID, tocA); err != nil {
		t.Fatal(err)
	}
	if _, err := chapters.ReplaceTOC(t.Context(), pool, userID, book.ID, srcB.ID, tocB); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, m := range []*repository.BookSourceMapping{
		{BookID: book.ID, SourceID: srcA.ID, BookURL: "https://src-a.example/book/1", SyncStatus: repository.MappingStatusActive, TotalChapters: 30, LastSyncedAt: &now},
		{BookID: book.ID, SourceID: srcB.ID, BookURL: "https://src-b.example/book/1", SyncStatus: repository.MappingStatusActive, TotalChapters: 30, LastSyncedAt: &now},
	} {
		if err := mappings.Upsert(t.Context(), pool, userID, m); err != nil {
			t.Fatal(err)
		}
	}

	// Create 25 bookmarks including pairs in the same chapter (same chapter_index, different offsets).
	origNotes := map[uuid.UUID]string{}
	for i := 0; i < 25; i++ {
		chIdx := int32((i / 2) + 2)
		offset := int32((i % 2) * 10)
		note := fmt.Sprintf("note-%d", i)
		excerpt := fmt.Sprintf("excerpt-%d", i)
		bm := &repository.Bookmark{
			UserID:       userID,
			BookID:       book.ID,
			ChapterIndex: chIdx,
			CharOffset:   offset,
			ChapterTitle: tocA[chIdx].Title,
			Excerpt:      &excerpt,
			Note:         &note,
		}
		if err := bookmarks.Create(t.Context(), pool, bm); err != nil {
			t.Fatalf("create bookmark %d: %v", i, err)
		}
		origNotes[bm.ID] = note
	}

	mappingSvc := NewMappingService(pool)
	if _, err := mappingSvc.Switch(t.Context(), userID, book.ID, srcB.ID, ptrStr("https://src-b.example/book/1"), false); err != nil {
		t.Fatalf("Switch failed: %v", err)
	}
	after, err := bookmarks.ListByBook(t.Context(), pool, userID, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 25 {
		t.Fatalf("expected 25 relocated bookmarks, got %d", len(after))
	}
	for _, bm := range after {
		wantNote, ok := origNotes[bm.ID]
		if !ok {
			t.Fatalf("unexpected bookmark ID %v", bm.ID)
		}
		if bm.Note == nil || *bm.Note != wantNote {
			t.Fatalf("bookmark %v note=%v want %q", bm.ID, bm.Note, wantNote)
		}
		// Verify chapter shifted by -1 (because tocB shifted titles by +1).
		if bm.ChapterTitle != tocB[bm.ChapterIndex].Title {
			t.Fatalf("bookmark %v title %q != target chapter title %q", bm.ID, bm.ChapterTitle, tocB[bm.ChapterIndex].Title)
		}
	}
}
