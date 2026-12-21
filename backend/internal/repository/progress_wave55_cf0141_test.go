//go:build integration

package repository

import (
	"context"
	"errors"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/repository/testutil"
)

func wave55Pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("YLREADER_REQUIRE_REAL_PG") == "1" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatalf("YLREADER_REQUIRE_REAL_PG=1 but TEST_DATABASE_URL is empty")
	}
	return testutil.TestPool(t)
}

type wave55ProgressRow struct {
	Count           int
	ChapterIndex    int32
	CharOffset      int32
	ChapterTitle    string
	NormalizedTitle string
	ChapterRatio    float64
	ProgressPercent float64
	Version         int64
	DeviceID        *string
	ServerUpdatedAt time.Time
}

func wave55ReadbackRow(t *testing.T, q Querier, userID, bookID uuid.UUID) wave55ProgressRow {
	t.Helper()
	ctx := context.Background()
	var out wave55ProgressRow
	if err := q.QueryRow(ctx,
		`SELECT COUNT(*) FROM reading_progress WHERE user_id = $1 AND book_id = $2`,
		userID, bookID,
	).Scan(&out.Count); err != nil {
		t.Fatalf("readback count: %v", err)
	}
	if out.Count == 1 {
		if err := q.QueryRow(ctx, `
			SELECT chapter_index, char_offset, chapter_title, normalized_title,
			       chapter_ratio::float8, progress_percent::float8,
			       version, device_id, server_updated_at
			FROM reading_progress
			WHERE user_id = $1 AND book_id = $2`,
			userID, bookID,
		).Scan(
			&out.ChapterIndex, &out.CharOffset, &out.ChapterTitle, &out.NormalizedTitle,
			&out.ChapterRatio, &out.ProgressPercent,
			&out.Version, &out.DeviceID, &out.ServerUpdatedAt,
		); err != nil {
			t.Fatalf("readback row: %v", err)
		}
	}
	return out
}

func wave55SeedCommittedBook(t *testing.T, pool *pgxpool.Pool, tag string) (uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	var userID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (username, password_hash) VALUES ($1, 'test') RETURNING id`,
		"w55_"+tag+"_"+uuid.NewString(),
	).Scan(&userID); err != nil {
		t.Fatalf("seed committed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID)
	})
	src := seedSource(t, pool, userID, "w55_"+tag+"_"+uuid.NewString()[:8])
	book := seedBook(t, pool, userID, src.ID, "w55_"+tag+"_"+uuid.NewString()[:8])
	return userID, src.ID, book.ID
}

// TestWave55_CF0141_UpdateMissingRowRejectsWithoutInsert verifies that Update()
// never implicitly inserts a new row when no persisted reading_progress record
// exists, across expectedVersion=99 and contract boundary versions.
func TestWave55_CF0141_UpdateMissingRowRejectsWithoutInsert(t *testing.T) {
	pool := wave55Pool(t)
	repo := NewProgressRepository()
	ctx := context.Background()

	cases := []struct {
		name            string
		expectedVersion int64
	}{
		{name: "expected_version_99", expectedVersion: 99},
		{name: "expected_version_1_synthetic", expectedVersion: 1},
		{name: "expected_version_2", expectedVersion: 2},
		{name: "expected_version_0", expectedVersion: 0},
		{name: "expected_version_neg1", expectedVersion: -1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx := testutil.BeginTx(t, pool)
			userID := mustSeedUser(t, tx)
			src := seedSource(t, tx, userID, "cf0141-"+tc.name)
			book := seedBook(t, tx, userID, src.ID, "cf0141-"+tc.name)

			pre := wave55ReadbackRow(t, tx, userID, book.ID)
			if pre.Count != 0 {
				t.Fatalf("precondition failed: expected 0 rows, got %d", pre.Count)
			}

			dev := "dev-" + tc.name
			p := &ReadingProgress{
				UserID:          userID,
				BookID:          book.ID,
				ChapterIndex:    7,
				CharOffset:      256,
				ChapterTitle:    "第7章 边界测试",
				NormalizedTitle: "n:7:边界测试",
				ChapterRatio:    0.25,
				ProgressPercent: 25.0,
				ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
				DeviceID:        &dev,
			}

			err := repo.Update(ctx, tx, p, tc.expectedVersion)
			post := wave55ReadbackRow(t, tx, userID, book.ID)
			exists, existsErr := repo.Exists(ctx, tx, userID, book.ID)
			if existsErr != nil {
				t.Fatalf("Exists: %v", existsErr)
			}

			t.Logf("case=%s expectedVersion=%d err=%v returned_version=%d db_count=%d db_version=%d exists=%v",
				tc.name, tc.expectedVersion, err, p.Version, post.Count, post.Version, exists)

			if !errors.Is(err, ErrVersionConflict) {
				t.Fatalf("Update on missing row (expectedVersion=%d): got err=%v (p.Version=%d, db_count=%d, db_version=%d), want ErrVersionConflict",
					tc.expectedVersion, err, p.Version, post.Count, post.Version)
			}
			if post.Count != 0 {
				t.Fatalf("Update on missing row implicitly inserted %d row(s) (db_version=%d)", post.Count, post.Version)
			}
			if exists {
				t.Fatalf("Exists() = true after rejected Update on missing row, want false")
			}
			got, getErr := repo.Get(ctx, tx, userID, book.ID)
			if getErr != nil {
				t.Fatalf("Get after rejected Update: %v", getErr)
			}
			if got.Version != 1 || got.ChapterIndex != 0 || got.CharOffset != 0 {
				t.Fatalf("Get after rejected Update returned non-synthetic state: %+v", got)
			}
		})
	}
}

// TestWave55_CF0141_UpdateCrossTenantMissingRowRejectsWithoutInsert verifies that
// calling Update() with another tenant's userID against an existing bookID does not
// implicitly insert a cross-tenant reading_progress row and leaves both tenants intact.
func TestWave55_CF0141_UpdateCrossTenantMissingRowRejectsWithoutInsert(t *testing.T) {
	pool := wave55Pool(t)
	tx := testutil.BeginTx(t, pool)
	repo := NewProgressRepository()
	ctx := context.Background()

	userA := mustSeedUser(t, tx)
	srcA := seedSource(t, tx, userA, "tenant-a")
	bookA1 := seedBook(t, tx, userA, srcA.ID, "tenant-a1")

	userB := mustSeedUser(t, tx)
	srcB := seedSource(t, tx, userB, "tenant-b")
	bookB1 := seedBook(t, tx, userB, srcB.ID, "tenant-b1")

	devA := "dev-a"
	initA := &ReadingProgress{
		UserID: userA, BookID: bookA1.ID,
		ChapterIndex: 10, CharOffset: 100,
		ChapterTitle: "A1-ch10", NormalizedTitle: "a1:10",
		ChapterRatio: 0.2, ProgressPercent: 20,
		ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		DeviceID:        &devA,
	}
	if err := repo.InsertInitial(ctx, tx, initA); err != nil {
		t.Fatalf("InsertInitial userA/bookA1: %v", err)
	}

	devB := "dev-b"
	initB := &ReadingProgress{
		UserID: userB, BookID: bookB1.ID,
		ChapterIndex: 20, CharOffset: 200,
		ChapterTitle: "B1-ch20", NormalizedTitle: "b1:20",
		ChapterRatio: 0.4, ProgressPercent: 40,
		ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		DeviceID:        &devB,
	}
	if err := repo.InsertInitial(ctx, tx, initB); err != nil {
		t.Fatalf("InsertInitial userB/bookB1: %v", err)
	}

	// Cross-tenant attempt: userB tries to Update(bookA1, expectedVersion=2).
	devCross := "dev-cross"
	cross := &ReadingProgress{
		UserID: userB, BookID: bookA1.ID,
		ChapterIndex: 88, CharOffset: 888,
		ChapterTitle: "CROSS", NormalizedTitle: "cross",
		ChapterRatio: 0.88, ProgressPercent: 88,
		ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		DeviceID:        &devCross,
	}
	err := repo.Update(ctx, tx, cross, initA.Version)
	crossRow := wave55ReadbackRow(t, tx, userB, bookA1.ID)
	rowA := wave55ReadbackRow(t, tx, userA, bookA1.ID)
	rowB := wave55ReadbackRow(t, tx, userB, bookB1.ID)

	t.Logf("cross_err=%v cross_count=%d cross_ver=%d rowA_ver=%d rowA_ch=%d rowB_ver=%d rowB_ch=%d",
		err, crossRow.Count, crossRow.Version, rowA.Version, rowA.ChapterIndex, rowB.Version, rowB.ChapterIndex)

	if !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("cross-tenant Update err = %v (cross_count=%d, cross_ver=%d), want ErrVersionConflict",
			err, crossRow.Count, crossRow.Version)
	}
	if crossRow.Count != 0 {
		t.Fatalf("cross-tenant Update implicitly inserted %d row(s) for (userB, bookA1)", crossRow.Count)
	}
	if rowA.Count != 1 || rowA.Version != 2 || rowA.ChapterIndex != 10 || rowA.CharOffset != 100 || rowA.ChapterTitle != "A1-ch10" {
		t.Fatalf("userA/bookA1 mutated: %+v", rowA)
	}
	if rowB.Count != 1 || rowB.Version != 2 || rowB.ChapterIndex != 20 || rowB.CharOffset != 200 || rowB.ChapterTitle != "B1-ch20" {
		t.Fatalf("userB/bookB1 mutated: %+v", rowB)
	}
}

// TestWave55_CF0141_ConcurrentUpdateMissingRowBothConflict verifies that two
// concurrent real transactions calling Update() on a missing row with expectedVersion=99
// both fail with ErrVersionConflict and leave 0 rows persisted.
func TestWave55_CF0141_ConcurrentUpdateMissingRowBothConflict(t *testing.T) {
	pool := wave55Pool(t)
	repo := NewProgressRepository()
	ctx := context.Background()

	userID, _, bookID := wave55SeedCommittedBook(t, pool, "conc-missing")

	type outcome struct {
		err     error
		version int64
	}
	results := make([]outcome, 2)
	var readyWg sync.WaitGroup
	readyWg.Add(2)
	startCh := make(chan struct{})
	var doneWg sync.WaitGroup
	doneWg.Add(2)

	for i := 0; i < 2; i++ {
		idx := i
		go func() {
			defer doneWg.Done()
			tx, err := pool.Begin(ctx)
			if err != nil {
				readyWg.Done()
				results[idx] = outcome{err: err}
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()

			dev := "conc-missing-dev"
			p := &ReadingProgress{
				UserID: userID, BookID: bookID,
				ChapterIndex: int32(10 + idx), CharOffset: int32(100 + idx),
				ChapterTitle: "并发缺失", NormalizedTitle: "conc:missing",
				ChapterRatio: 0.1, ProgressPercent: 10,
				ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
				DeviceID:        &dev,
			}

			readyWg.Done()
			<-startCh

			err = repo.Update(ctx, tx, p, 99)
			if err == nil {
				if cerr := tx.Commit(ctx); cerr != nil {
					err = cerr
				}
			}
			results[idx] = outcome{err: err, version: p.Version}
		}()
	}

	readyWg.Wait()
	close(startCh)
	doneWg.Wait()

	row := wave55ReadbackRow(t, pool, userID, bookID)
	t.Logf("tx0=(err=%v,ver=%d) tx1=(err=%v,ver=%d) committed_db_count=%d committed_db_ver=%d",
		results[0].err, results[0].version, results[1].err, results[1].version, row.Count, row.Version)

	for i, res := range results {
		if !errors.Is(res.err, ErrVersionConflict) {
			t.Fatalf("goroutine %d on missing row: got err=%v (version=%d), want ErrVersionConflict (db_count=%d)",
				i, res.err, res.version, row.Count)
		}
	}
	if row.Count != 0 {
		t.Fatalf("committed DB has %d rogue row(s) after concurrent missing-row Updates, want 0", row.Count)
	}
}

// TestWave55_CF0141_PositiveControlsInitialUpdateMismatchAndScope verifies all
// positive controls: InsertInitial initial creation & conflict, existing row
// matching-version update, wrong-version rejection without mutation, and
// same-account different-book + cross-tenant isolation.
func TestWave55_CF0141_PositiveControlsInitialUpdateMismatchAndScope(t *testing.T) {
	pool := wave55Pool(t)
	repo := NewProgressRepository()
	ctx := context.Background()

	t.Run("initial_creation_and_conflict", func(t *testing.T) {
		tx := testutil.BeginTx(t, pool)
		userID := mustSeedUser(t, tx)
		src := seedSource(t, tx, userID, "pos-init")
		book1 := seedBook(t, tx, userID, src.ID, "pos-init-1")
		book2 := seedBook(t, tx, userID, src.ID, "pos-init-2")

		empty, err := repo.Get(ctx, tx, userID, book1.ID)
		if err != nil {
			t.Fatalf("Get empty: %v", err)
		}
		if empty.Version != 1 || empty.ChapterIndex != 0 || empty.CharOffset != 0 {
			t.Fatalf("empty Get = %+v, want synthetic version=1", empty)
		}
		ok, err := repo.Exists(ctx, tx, userID, book1.ID)
		if err != nil || ok {
			t.Fatalf("Exists before InsertInitial = (%v, %v), want (false, nil)", ok, err)
		}

		dev := "phone-init"
		ts := time.Now().UTC().Truncate(time.Microsecond)
		p := &ReadingProgress{
			UserID: userID, BookID: book1.ID,
			ChapterIndex: 3, CharOffset: 42,
			ChapterTitle: "第3章 初次创建", NormalizedTitle: "n:3:初次创建",
			ChapterRatio: 0.12345, ProgressPercent: 12.35,
			ClientUpdatedAt: ts, DeviceID: &dev,
		}
		if err := repo.InsertInitial(ctx, tx, p); err != nil {
			t.Fatalf("InsertInitial: %v", err)
		}
		if p.Version != 2 || p.ServerUpdatedAt.IsZero() {
			t.Fatalf("InsertInitial returned version=%d serverUpdatedAt=%v, want 2 and non-zero", p.Version, p.ServerUpdatedAt)
		}

		row := wave55ReadbackRow(t, tx, userID, book1.ID)
		if row.Count != 1 || row.Version != 2 || row.ChapterIndex != 3 || row.CharOffset != 42 ||
			row.ChapterTitle != "第3章 初次创建" || row.NormalizedTitle != "n:3:初次创建" ||
			math.Abs(row.ChapterRatio-0.12345) > 1e-9 || math.Abs(row.ProgressPercent-12.35) > 0.01 ||
			row.DeviceID == nil || *row.DeviceID != dev {
			t.Fatalf("InsertInitial SQL readback mismatch: %+v", row)
		}

		// Second InsertInitial on version=2 must conflict and leave row unchanged.
		dup := *p
		dup.ChapterIndex = 9
		if err := repo.InsertInitial(ctx, tx, &dup); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("second InsertInitial err = %v, want ErrVersionConflict", err)
		}
		rowAfter := wave55ReadbackRow(t, tx, userID, book1.ID)
		if rowAfter.Version != 2 || rowAfter.ChapterIndex != 3 {
			t.Fatalf("row mutated after conflicted InsertInitial: %+v", rowAfter)
		}

		// Legacy/concurrent version=1 row: InsertInitial advances 1 -> 2.
		if _, err := tx.Exec(ctx,
			`INSERT INTO reading_progress (user_id, book_id, chapter_index, char_offset, version) VALUES ($1, $2, 1, 5, 1)`,
			userID, book2.ID,
		); err != nil {
			t.Fatalf("seed v1 row: %v", err)
		}
		p2 := &ReadingProgress{
			UserID: userID, BookID: book2.ID,
			ChapterIndex: 2, CharOffset: 10,
			ChapterTitle: "v1->v2", NormalizedTitle: "n:2",
			ChapterRatio: 0.2, ProgressPercent: 20,
			ClientUpdatedAt: ts, DeviceID: &dev,
		}
		if err := repo.InsertInitial(ctx, tx, p2); err != nil {
			t.Fatalf("InsertInitial on v1 row: %v", err)
		}
		if p2.Version != 2 {
			t.Fatalf("InsertInitial on v1 row version = %d, want 2", p2.Version)
		}
	})

	t.Run("existing_row_matching_and_wrong_version", func(t *testing.T) {
		tx := testutil.BeginTx(t, pool)
		userID := mustSeedUser(t, tx)
		src := seedSource(t, tx, userID, "pos-upd")
		book := seedBook(t, tx, userID, src.ID, "pos-upd")

		dev1 := "dev-init"
		p := &ReadingProgress{
			UserID: userID, BookID: book.ID,
			ChapterIndex: 10, CharOffset: 128,
			ChapterTitle: "第10章", NormalizedTitle: "n:10",
			ChapterRatio: 0.20, ProgressPercent: 20.0,
			ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
			DeviceID:        &dev1,
		}
		if err := repo.InsertInitial(ctx, tx, p); err != nil {
			t.Fatalf("InsertInitial: %v", err)
		}

		// Matching expectedVersion=2 with ProgressPercent=0 auto-derived from ChapterRatio=0.35.
		dev2 := "tablet-1"
		upd := &ReadingProgress{
			UserID: userID, BookID: book.ID,
			ChapterIndex: 15, CharOffset: 320,
			ChapterTitle: "第15章 正常推进", NormalizedTitle: "n:15:正常推进",
			ChapterRatio: 0.35, ProgressPercent: 0,
			ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
			DeviceID:        &dev2,
		}
		if err := repo.Update(ctx, tx, upd, 2); err != nil {
			t.Fatalf("Update matching version=2: %v", err)
		}
		if upd.Version != 3 || math.Abs(upd.ProgressPercent-35.0) > 1e-6 || upd.ServerUpdatedAt.IsZero() {
			t.Fatalf("Update returned unexpected state: %+v", upd)
		}

		row := wave55ReadbackRow(t, tx, userID, book.ID)
		if row.Count != 1 || row.Version != 3 || row.ChapterIndex != 15 || row.CharOffset != 320 ||
			row.ChapterTitle != "第15章 正常推进" || row.NormalizedTitle != "n:15:正常推进" ||
			math.Abs(row.ChapterRatio-0.35) > 1e-9 || math.Abs(row.ProgressPercent-35.0) > 0.01 ||
			row.DeviceID == nil || *row.DeviceID != dev2 {
			t.Fatalf("SQL readback after matching Update mismatch: %+v", row)
		}

		// Wrong versions (stale=2, future=99, low=1) must all return ErrVersionConflict without mutation.
		for _, badVer := range []int64{2, 99, 1} {
			devBad := "dev-bad"
			bad := &ReadingProgress{
				UserID: userID, BookID: book.ID,
				ChapterIndex: 99, CharOffset: 999,
				ChapterTitle: "BAD", NormalizedTitle: "bad",
				ChapterRatio: 0.99, ProgressPercent: 99,
				ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
				DeviceID:        &devBad,
			}
			if err := repo.Update(ctx, tx, bad, badVer); !errors.Is(err, ErrVersionConflict) {
				t.Fatalf("Update with wrong version=%d: got err=%v, want ErrVersionConflict", badVer, err)
			}
			still := wave55ReadbackRow(t, tx, userID, book.ID)
			if still.Count != 1 || still.Version != 3 || still.ChapterIndex != 15 || still.CharOffset != 320 || still.DeviceID == nil || *still.DeviceID != dev2 {
				t.Fatalf("row mutated after wrong version=%d Update: %+v", badVer, still)
			}
		}
	})

	t.Run("same_account_different_book_and_other_tenant_untouched", func(t *testing.T) {
		tx := testutil.BeginTx(t, pool)
		userA := mustSeedUser(t, tx)
		srcA := seedSource(t, tx, userA, "scope-a")
		bookA1 := seedBook(t, tx, userA, srcA.ID, "scope-a1")
		bookA2 := seedBook(t, tx, userA, srcA.ID, "scope-a2")
		bookA3 := seedBook(t, tx, userA, srcA.ID, "scope-a3-empty")

		userB := mustSeedUser(t, tx)
		srcB := seedSource(t, tx, userB, "scope-b")
		bookB1 := seedBook(t, tx, userB, srcB.ID, "scope-b1")

		devA1, devA2, devB1 := "a1", "a2", "b1"
		ts := time.Now().UTC().Truncate(time.Microsecond)
		if err := repo.InsertInitial(ctx, tx, &ReadingProgress{
			UserID: userA, BookID: bookA1.ID, ChapterIndex: 1, CharOffset: 11,
			ChapterTitle: "A1", NormalizedTitle: "a1", ChapterRatio: 0.1, ProgressPercent: 10,
			ClientUpdatedAt: ts, DeviceID: &devA1,
		}); err != nil {
			t.Fatalf("init A1: %v", err)
		}
		if err := repo.InsertInitial(ctx, tx, &ReadingProgress{
			UserID: userA, BookID: bookA2.ID, ChapterIndex: 2, CharOffset: 22,
			ChapterTitle: "A2", NormalizedTitle: "a2", ChapterRatio: 0.2, ProgressPercent: 20,
			ClientUpdatedAt: ts, DeviceID: &devA2,
		}); err != nil {
			t.Fatalf("init A2: %v", err)
		}
		if err := repo.InsertInitial(ctx, tx, &ReadingProgress{
			UserID: userB, BookID: bookB1.ID, ChapterIndex: 3, CharOffset: 33,
			ChapterTitle: "B1", NormalizedTitle: "b1", ChapterRatio: 0.3, ProgressPercent: 30,
			ClientUpdatedAt: ts, DeviceID: &devB1,
		}); err != nil {
			t.Fatalf("init B1: %v", err)
		}

		devNew := "a1-updated"
		if err := repo.Update(ctx, tx, &ReadingProgress{
			UserID: userA, BookID: bookA1.ID, ChapterIndex: 5, CharOffset: 55,
			ChapterTitle: "A1-new", NormalizedTitle: "a1:new", ChapterRatio: 0.5, ProgressPercent: 50,
			ClientUpdatedAt: ts, DeviceID: &devNew,
		}, 2); err != nil {
			t.Fatalf("update A1: %v", err)
		}

		rA1 := wave55ReadbackRow(t, tx, userA, bookA1.ID)
		rA2 := wave55ReadbackRow(t, tx, userA, bookA2.ID)
		rA3 := wave55ReadbackRow(t, tx, userA, bookA3.ID)
		rB1 := wave55ReadbackRow(t, tx, userB, bookB1.ID)

		if rA1.Count != 1 || rA1.Version != 3 || rA1.ChapterIndex != 5 || rA1.CharOffset != 55 {
			t.Fatalf("A1 unexpected: %+v", rA1)
		}
		if rA2.Count != 1 || rA2.Version != 2 || rA2.ChapterIndex != 2 || rA2.CharOffset != 22 {
			t.Fatalf("A2 side effect: %+v", rA2)
		}
		if rA3.Count != 0 {
			t.Fatalf("A3 side effect (should have 0 rows): %+v", rA3)
		}
		if rB1.Count != 1 || rB1.Version != 2 || rB1.ChapterIndex != 3 || rB1.CharOffset != 33 {
			t.Fatalf("B1 cross-tenant side effect: %+v", rB1)
		}
	})
}

// TestWave55_CF0141_ControlledConcurrentSameVersionUpdate runs two controlled
// real PostgreSQL transactions updating the same existing progress row with the
// same expectedVersion=2: tx1 acquires the row lock and updates 2->3, tx2 blocks
// on the row lock (verified via pg_stat_activity), tx1 commits, tx2 unblocks and
// receives ErrVersionConflict, and independent SQL readback confirms tx1 won cleanly.
func TestWave55_CF0141_ControlledConcurrentSameVersionUpdate(t *testing.T) {
	pool := wave55Pool(t)
	repo := NewProgressRepository()
	ctx := context.Background()

	userID, _, bookID := wave55SeedCommittedBook(t, pool, "conc-same-ver")

	devInit := "init"
	initRow := &ReadingProgress{
		UserID: userID, BookID: bookID,
		ChapterIndex: 5, CharOffset: 50,
		ChapterTitle: "第5章 初始", NormalizedTitle: "n:5",
		ChapterRatio: 0.1, ProgressPercent: 10,
		ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		DeviceID:        &devInit,
	}
	if err := repo.InsertInitial(ctx, pool, initRow); err != nil {
		t.Fatalf("committed InsertInitial: %v", err)
	}
	if initRow.Version != 2 {
		t.Fatalf("initial version = %d, want 2", initRow.Version)
	}

	tx1, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatalf("begin tx1: %v", err)
	}
	defer func() { _ = tx1.Rollback(ctx) }()

	tx2, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		t.Fatalf("begin tx2: %v", err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()

	var tx2Pid int32
	if err := tx2.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&tx2Pid); err != nil {
		t.Fatalf("tx2 pg_backend_pid: %v", err)
	}

	// Step 1: tx1 updates version 2 -> 3 and holds row lock uncommitted.
	dev1 := "tx1-winner"
	p1 := &ReadingProgress{
		UserID: userID, BookID: bookID,
		ChapterIndex: 6, CharOffset: 60,
		ChapterTitle: "第6章 TX1", NormalizedTitle: "n:6",
		ChapterRatio: 0.2, ProgressPercent: 20,
		ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
		DeviceID:        &dev1,
	}
	if err := repo.Update(ctx, tx1, p1, 2); err != nil {
		t.Fatalf("tx1 Update(expected=2): %v", err)
	}
	if p1.Version != 3 {
		t.Fatalf("tx1 version = %d, want 3", p1.Version)
	}

	// Step 2: tx2 attempts Update(expected=2) concurrently and must block on tx1's row lock.
	tx2Done := make(chan error, 1)
	go func() {
		dev2 := "tx2-loser"
		p2 := &ReadingProgress{
			UserID: userID, BookID: bookID,
			ChapterIndex: 7, CharOffset: 70,
			ChapterTitle: "第7章 TX2", NormalizedTitle: "n:7",
			ChapterRatio: 0.3, ProgressPercent: 30,
			ClientUpdatedAt: time.Now().UTC().Truncate(time.Microsecond),
			DeviceID:        &dev2,
		}
		tx2Done <- repo.Update(ctx, tx2, p2, 2)
	}()

	// Deterministic wait: observe tx2 waiting on Lock in pg_stat_activity before committing tx1.
	waitDeadline := time.Now().Add(3 * time.Second)
	observedLock := false
	var waitEvent string
	for time.Now().Before(waitDeadline) {
		select {
		case earlyErr := <-tx2Done:
			t.Fatalf("tx2 returned before tx1 committed (did not wait on row lock): err=%v", earlyErr)
		default:
		}
		var wet, we *string
		if qerr := pool.QueryRow(ctx,
			`SELECT wait_event_type, wait_event FROM pg_stat_activity WHERE pid = $1`, tx2Pid,
		).Scan(&wet, &we); qerr == nil && wet != nil && *wet == "Lock" {
			observedLock = true
			if we != nil {
				waitEvent = *we
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !observedLock {
		t.Fatalf("timed out waiting to observe tx2 (pid=%d) blocked on Lock in pg_stat_activity", tx2Pid)
	}

	// Step 3: commit tx1; tx2 must unblock and fail with ErrVersionConflict.
	if err := tx1.Commit(ctx); err != nil {
		t.Fatalf("commit tx1: %v", err)
	}

	var tx2Err error
	select {
	case tx2Err = <-tx2Done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for tx2 to finish after tx1 commit")
	}
	_ = tx2.Rollback(ctx)

	if !errors.Is(tx2Err, ErrVersionConflict) {
		t.Fatalf("tx2 Update after tx1 commit: got err=%v, want ErrVersionConflict", tx2Err)
	}

	// Step 4: independent readback from fresh pool connection.
	finalRow := wave55ReadbackRow(t, pool, userID, bookID)
	t.Logf("sync_lock_observed=%v wait_event=%s tx1_ver=%d tx2_err=%v final_count=%d final_ver=%d final_ch=%d final_offset=%d final_dev=%v",
		observedLock, waitEvent, p1.Version, tx2Err, finalRow.Count, finalRow.Version, finalRow.ChapterIndex, finalRow.CharOffset, *finalRow.DeviceID)

	if finalRow.Count != 1 || finalRow.Version != 3 || finalRow.ChapterIndex != 6 ||
		finalRow.CharOffset != 60 || finalRow.DeviceID == nil || *finalRow.DeviceID != dev1 {
		t.Fatalf("independent readback after concurrent update mismatch: %+v", finalRow)
	}
}
