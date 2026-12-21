//go:build integration

package repository

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository/testutil"
)

func requireRealPGWave58(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("YLREADER_REQUIRE_REAL_PG") == "1" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("YLREADER_REQUIRE_REAL_PG=1 requires TEST_DATABASE_URL; refusing SKIP")
	}
	return testutil.TestPool(t)
}

func seedCommittedUserWave58(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	var userID uuid.UUID
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO users (username, password_hash) VALUES ($1, 'test') RETURNING id`,
		"w58_"+uuid.NewString()).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	return userID
}

type mappingSnapshotWave58 struct {
	SourceID uuid.UUID
	BookURL  string
	Status   string
}

func readMappingsWave58(t *testing.T, q Querier, bookID uuid.UUID) []mappingSnapshotWave58 {
	t.Helper()
	rows, err := q.Query(context.Background(),
		`SELECT source_id, book_url, sync_status::text
		 FROM book_source_mappings
		 WHERE book_id = $1
		 ORDER BY source_id, book_url`, bookID)
	if err != nil {
		t.Fatalf("query mappings: %v", err)
	}
	defer rows.Close()
	var out []mappingSnapshotWave58
	for rows.Next() {
		var m mappingSnapshotWave58
		if err := rows.Scan(&m.SourceID, &m.BookURL, &m.Status); err != nil {
			t.Fatalf("scan mapping: %v", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	return out
}

func assertUniqueActiveMappingWave58(t *testing.T, q Querier, bookID, wantSourceID uuid.UUID, wantURL string) {
	t.Helper()
	var activeSrc *uuid.UUID
	var activeURL *string
	if err := q.QueryRow(context.Background(),
		`SELECT active_source_id, active_book_url FROM books WHERE id = $1`, bookID).Scan(&activeSrc, &activeURL); err != nil {
		t.Fatalf("read book active source: %v", err)
	}
	if activeSrc == nil || *activeSrc != wantSourceID || activeURL == nil || *activeURL != wantURL {
		t.Fatalf("books active=(%v, %v), want (%s, %s)", activeSrc, activeURL, wantSourceID, wantURL)
	}
	snaps := readMappingsWave58(t, q, bookID)
	activeCount := 0
	matchedTarget := false
	for _, m := range snaps {
		if m.Status == "active" {
			activeCount++
			if m.SourceID == wantSourceID && m.BookURL == wantURL {
				matchedTarget = true
			}
		}
	}
	if activeCount != 1 || !matchedTarget {
		t.Fatalf("active mapping invariant violated: activeCount=%d matchedTarget=%t snaps=%+v", activeCount, matchedTarget, snaps)
	}
}

func pgSQLStateWave58(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code + ":" + pgErr.ConstraintName
	}
	return ""
}

// TestWave58CF0127_PositiveControls verifies already-working UpdateActiveSource behaviors,
// rollback atomicity, and cross-user/cross-book isolation on real PostgreSQL.
func TestWave58CF0127_PositiveControls(t *testing.T) {
	pool := requireRealPGWave58(t)
	ctx := context.Background()
	books := NewBookRepository()
	mappings := NewMappingRepository()

	t.Run("normal_switch_and_historical_reuse_and_multi_source_cycle", func(t *testing.T) {
		userID := seedCommittedUserWave58(t, pool)
		otherUserID := seedCommittedUserWave58(t, pool)
		srcA := seedSource(t, pool, userID, "cf0127_pos_a")
		srcB := seedSource(t, pool, userID, "cf0127_pos_b")
		srcC := seedSource(t, pool, userID, "cf0127_pos_c")
		otherSrc := seedSource(t, pool, otherUserID, "cf0127_pos_other")

		book := seedBook(t, pool, userID, srcA.ID, "cf0127_pos_main")
		peerBook := seedBook(t, pool, userID, srcA.ID, "cf0127_pos_peer")
		otherUserBook := seedBook(t, pool, otherUserID, otherSrc.ID, "cf0127_pos_foreign")

		urlA := *book.ActiveBookURL
		urlB := "https://example.com/book/cf0127_pos_b"
		urlC := "https://example.com/book/cf0127_pos_c"

		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: urlA, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed active A: %v", err)
		}
		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcB.ID, BookURL: urlB, SyncStatus: MappingStatusStale,
		}); err != nil {
			t.Fatalf("seed historical stale B: %v", err)
		}
		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: peerBook.ID, SourceID: srcA.ID, BookURL: *peerBook.ActiveBookURL, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed peer active: %v", err)
		}
		if err := mappings.Upsert(ctx, pool, otherUserID, &BookSourceMapping{
			BookID: otherUserBook.ID, SourceID: otherSrc.ID, BookURL: *otherUserBook.ActiveBookURL, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed foreign active: %v", err)
		}

		// 1) A -> B (historical mapping reuse)
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx1: %v", err)
		}
		if err := books.UpdateActiveSource(ctx, tx, userID, book.ID, srcB.ID, urlB); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("A->B failed: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit tx1: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcB.ID, urlB)

		// 2) Repeat same target (B, urlB)
		tx, err = pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx2: %v", err)
		}
		if err := books.UpdateActiveSource(ctx, tx, userID, book.ID, srcB.ID, urlB); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("repeat B->B same URL failed: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit tx2: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcB.ID, urlB)

		// 3) B -> C (new mapping) -> A (back to historical stale A)
		for _, step := range []struct {
			sid uuid.UUID
			u   string
		}{{srcC.ID, urlC}, {srcA.ID, urlA}} {
			tx, err = pool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin cycle tx: %v", err)
			}
			if err := books.UpdateActiveSource(ctx, tx, userID, book.ID, step.sid, step.u); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("cycle switch to %s failed: %v", step.u, err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatalf("commit cycle tx: %v", err)
			}
			assertUniqueActiveMappingWave58(t, pool, book.ID, step.sid, step.u)
		}

		// 4) Controlled rollback leaves committed state untouched
		tx, err = pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin rollback tx: %v", err)
		}
		if err := books.UpdateActiveSource(ctx, tx, userID, book.ID, srcB.ID, urlB); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("rollback pre-step failed: %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("rollback tx: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcA.ID, urlA)

		// 5) Cross-book and cross-user isolation
		assertUniqueActiveMappingWave58(t, pool, peerBook.ID, srcA.ID, *peerBook.ActiveBookURL)
		assertUniqueActiveMappingWave58(t, pool, otherUserBook.ID, otherSrc.ID, *otherUserBook.ActiveBookURL)
	})
}

// TestWave58CF0127_RedDefects reproduces live YL-CF-0127 defects on BookRepository.UpdateActiveSource.
func TestWave58CF0127_RedDefects(t *testing.T) {
	pool := requireRealPGWave58(t)
	ctx := context.Background()
	books := NewBookRepository()
	mappings := NewMappingRepository()

	t.Run("same_source_new_url_insert", func(t *testing.T) {
		userID := seedCommittedUserWave58(t, pool)
		srcA := seedSource(t, pool, userID, "cf0127_red_same_new")
		book := seedBook(t, pool, userID, srcA.ID, "cf0127_red_same_new")
		url1 := *book.ActiveBookURL
		url2 := "https://example.com/book/cf0127_red_same_new_v2"

		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: url1, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed active url1: %v", err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		err = books.UpdateActiveSource(ctx, tx, userID, book.ID, srcA.ID, url2)
		if err != nil {
			t.Fatalf("REPRODUCED YL-CF-0127 same-source new URL failed: sqlstate=%s err=%v", pgSQLStateWave58(err), err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcA.ID, url2)
	})

	t.Run("same_source_existing_historical_url", func(t *testing.T) {
		userID := seedCommittedUserWave58(t, pool)
		srcA := seedSource(t, pool, userID, "cf0127_red_same_hist")
		book := seedBook(t, pool, userID, srcA.ID, "cf0127_red_same_hist")
		url1 := *book.ActiveBookURL
		url2 := "https://example.com/book/cf0127_red_same_hist_v2"

		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: url1, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed active url1: %v", err)
		}
		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: url2, SyncStatus: MappingStatusStale,
		}); err != nil {
			t.Fatalf("seed stale url2: %v", err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		err = books.UpdateActiveSource(ctx, tx, userID, book.ID, srcA.ID, url2)
		if err != nil {
			t.Fatalf("REPRODUCED YL-CF-0127 same-source historical URL failed: sqlstate=%s err=%v", pgSQLStateWave58(err), err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcA.ID, url2)
	})

	t.Run("target_source_has_prior_active_different_url", func(t *testing.T) {
		userID := seedCommittedUserWave58(t, pool)
		srcA := seedSource(t, pool, userID, "cf0127_red_tgt_a")
		srcB := seedSource(t, pool, userID, "cf0127_red_tgt_b")
		book := seedBook(t, pool, userID, srcA.ID, "cf0127_red_tgt")
		urlA := *book.ActiveBookURL
		urlBOld := "https://example.com/book/cf0127_red_tgt_b_old"
		urlBNew := "https://example.com/book/cf0127_red_tgt_b_new"

		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: urlA, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed active A: %v", err)
		}
		// Historical inconsistent active row already on target source B with older URL
		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcB.ID, BookURL: urlBOld, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed prior active B_old: %v", err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		err = books.UpdateActiveSource(ctx, tx, userID, book.ID, srcB.ID, urlBNew)
		if err != nil {
			t.Fatalf("REPRODUCED YL-CF-0127 target-source prior active conflict: sqlstate=%s err=%v", pgSQLStateWave58(err), err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcB.ID, urlBNew)
	})

	t.Run("orphan_active_mapping_on_third_source_demoted", func(t *testing.T) {
		userID := seedCommittedUserWave58(t, pool)
		srcA := seedSource(t, pool, userID, "cf0127_red_orph_a")
		srcB := seedSource(t, pool, userID, "cf0127_red_orph_b")
		srcC := seedSource(t, pool, userID, "cf0127_red_orph_c")
		book := seedBook(t, pool, userID, srcA.ID, "cf0127_red_orph")
		urlA := *book.ActiveBookURL
		urlB := "https://example.com/book/cf0127_red_orph_b"
		urlC := "https://example.com/book/cf0127_red_orph_c"

		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcA.ID, BookURL: urlA, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed active A: %v", err)
		}
		if err := mappings.Upsert(ctx, pool, userID, &BookSourceMapping{
			BookID: book.ID, SourceID: srcC.ID, BookURL: urlC, SyncStatus: MappingStatusActive,
		}); err != nil {
			t.Fatalf("seed orphan active C: %v", err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()

		if err := books.UpdateActiveSource(ctx, tx, userID, book.ID, srcB.ID, urlB); err != nil {
			t.Fatalf("UpdateActiveSource A->B: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		assertUniqueActiveMappingWave58(t, pool, book.ID, srcB.ID, urlB)
	})
}
