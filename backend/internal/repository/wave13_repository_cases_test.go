//go:build integration

package repository

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"yreader/backend/internal/repository/testutil"
)

func TestWave13CoverFallback(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	user, peer := mustSeedUser(t, tx), mustSeedUser(t, tx)
	src := seedSource(t, tx, user, "cover")
	other := seedSource(t, tx, peer, "cover")
	book := seedBook(t, tx, user, src.ID, "cover")
	seedBook(t, tx, peer, other.ID, "cover")
	const fallback, custom = "https://fixture.invalid/default", "https://fixture.invalid/custom"
	if _, err := tx.Exec(ctx, `UPDATE books SET cover_url=$1 WHERE user_id=$2 AND id=$3`, fallback, user, book.ID); err != nil {
		t.Fatal(err)
	}
	check := func(wantCustom *string, wantEffective string) {
		t.Helper()
		var gotCustom *string
		if err := tx.QueryRow(ctx, `SELECT custom_cover_url FROM books WHERE user_id=$1 AND id=$2`, user, book.ID).Scan(&gotCustom); err != nil {
			t.Fatal(err)
		}
		if (gotCustom == nil) != (wantCustom == nil) || (wantCustom != nil && *gotCustom != *wantCustom) {
			t.Fatal("persisted custom_cover_url does not match SQL NULL or the selected custom value")
		}
		items, total, err := NewBookshelfRepository().ListPage(ctx, tx, user, BookshelfFilter{Limit: 20})
		if err != nil || total != 1 || len(items) != 1 || items[0].ID != book.ID ||
			items[0].CoverURL == nil || *items[0].CoverURL != wantEffective {
			t.Fatalf("owned bookshelf cover total=%d rows=%d expected=%s err=%v", total, len(items), wantEffective, err)
		}
	}
	check(nil, fallback)
	b, err := NewBookRepository().Get(ctx, tx, user, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewBookRepository().UpdateMeta(ctx, tx, user, book.ID, BookPatch{CustomCoverURL: ptr(custom)}, b.Version); err != nil {
		t.Fatal(err)
	}
	check(ptr(custom), custom)
	t.Log("SQL NULL uses default; explicit custom URL wins; peer book excluded from the owned result")
}

func TestWave13RepositoryImportAndSourceFilter(t *testing.T) {
	pool := testutil.TestPool(t)
	ctx := t.Context()
	user, peer := seedCommittedUser(t, pool), seedCommittedUser(t, pool)
	repo := NewSourceRepository()
	seedSource(t, pool, peer, "duplicate")
	src := seedSource(t, pool, user, "duplicate")
	local := &BookSource{UserID: user, BookSourceURL: "https://fixture.invalid/local", BookSourceName: "Internal", BookSourceType: 3}
	if err := repo.Create(ctx, pool, local); err != nil {
		t.Fatal(err)
	}
	all, count, err := repo.List(ctx, pool, user, SourceListFilter{})
	if err != nil || count != 2 || len(all) != 2 {
		t.Fatalf("before filtering count=%d rows=%d err=%v", count, len(all), err)
	}
	filtered, count, err := repo.List(ctx, pool, user, SourceListFilter{ExcludeLocal: true})
	if err != nil || count != 1 || len(filtered) != 1 || filtered[0].ID != src.ID {
		t.Fatalf("filtered count=%d rows=%d err=%v", count, len(filtered), err)
	}
	// Normal import uses a pool, so one rejected row does not abort other statements.
	report, err := NewImportExportRepository().Import(ctx, pool, user, []json.RawMessage{
		json.RawMessage(`{"bookSourceUrl":"https://example.com/duplicate","bookSourceName":"duplicate"}`),
		json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/invalid","bookSourceName":"invalid\u0000"}`),
		json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/success","bookSourceName":"persisted"}`),
	}, ImportOptions{})
	if err != nil || report.Skipped != 1 || report.Failed != 1 || report.Success != 1 || len(report.IDs) != 1 ||
		len(report.Duplicates) != 1 || report.Duplicates[0].Name != src.BookSourceName {
		t.Fatalf("row-by-row import: %+v err=%v", report, err)
	}
	added, err := repo.Get(ctx, pool, user, report.IDs[0])
	if err != nil || added.Version != 1 || added.BookSourceName != "persisted" {
		t.Fatalf("valid import row not persisted: %+v %v", added, err)
	}
	old, err := repo.Get(ctx, pool, user, src.ID)
	if err != nil || old.Version != src.Version || old.BookSourceName != src.BookSourceName {
		t.Fatalf("duplicate changed original row: %+v %v", old, err)
	}
	t.Log("local filter: 2→1, skipped=1 failed=1 success=1, original version preserved")
}

func TestWave13DuplicateSourceEditLeavesState(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	user := mustSeedUser(t, tx)
	repo := NewSourceRepository()
	first, second := seedSource(t, tx, user, "first"), seedSource(t, tx, user, "second")
	first.BookSourceURL = "https://fixture.invalid/edited"
	if err := repo.UpdateVersioned(ctx, tx, first, first.Version); err != nil {
		t.Fatal(err)
	}
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bad := *first
	bad.BookSourceURL = second.BookSourceURL
	collision := repo.UpdateVersioned(ctx, savepoint, &bad, first.Version)
	var pgErr *pgconn.PgError
	if !errors.As(collision, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "uq_book_sources_user_url" {
		t.Fatalf("expected unique-URL constraint, got %v", collision)
	}
	if err := savepoint.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, tx, user, first.ID)
	if err != nil || got.Version != first.Version || got.BookSourceURL != first.BookSourceURL {
		t.Fatalf("duplicate URL edit changed data: %+v %v", got, err)
	}
	t.Logf("duplicate URL rejected by PostgreSQL; previous URL/version=%s/%d, ErrDuplicate mapped=%t", got.BookSourceURL, got.Version, errors.Is(collision, ErrDuplicate))
}

func TestWave13HistoricalJobState(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	user, peer := mustSeedUser(t, tx), mustSeedUser(t, tx)
	repo := NewJobRepository()
	job, err := repo.Create(ctx, tx, user, "full_cache", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByID(ctx, tx, peer, job.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("peer sees owned job: %v", err)
	}
	if err := repo.MarkSucceeded(ctx, tx, job.ID, 100, map[string]any{"total": 3}); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkFailed(ctx, tx, job.ID, "internal_error", "synthetic late failure"); err != nil {
		t.Fatal(err)
	}
	final, err := repo.GetByID(ctx, tx, user, job.ID)
	if err != nil || final.Status != "succeeded" || final.Progress != 100 || final.FinishedAt == nil || final.Result == nil {
		t.Fatalf("historical final state: %+v %v", final, err)
	}
	var result struct{ Total int }
	if err := json.Unmarshal(*final.Result, &result); err != nil || result.Total != 3 {
		t.Fatalf("historical final result: %+v %v", result, err)
	}
	t.Logf("job status=%s progress=%d total=%d; late failure and unrelated user had no effect", final.Status, final.Progress, result.Total)
}

func TestWave13TOCStateSourceVersion(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	user, peer := mustSeedUser(t, tx), mustSeedUser(t, tx)
	source := seedSource(t, tx, user, "toc-state")
	chapters := NewChapterRepository()
	if err := chapters.LockTOCSource(ctx, tx, user, source.ID, source.Version); err != nil {
		t.Fatalf("current source: %v", err)
	}
	if err := chapters.LockTOCSource(ctx, tx, peer, source.ID, source.Version); !errors.Is(err, ErrNotFound) {
		t.Fatalf("peer source: %v", err)
	}
	original := source.Version
	source.BookSourceName = "Edited"
	if err := NewSourceRepository().UpdateVersioned(ctx, tx, source, original); err != nil {
		t.Fatal(err)
	}
	if err := chapters.LockTOCSource(ctx, tx, user, source.ID, original); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("old source version: %v", err)
	}
	if err := chapters.LockTOCSource(ctx, tx, user, source.ID, source.Version); err != nil {
		t.Fatalf("new source version: %v", err)
	}
	source.Enabled = false
	if err := NewSourceRepository().UpdateVersioned(ctx, tx, source, source.Version); err != nil {
		t.Fatal(err)
	}
	if err := chapters.LockTOCSource(ctx, tx, user, source.ID, source.Version); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("disabled source with current version: %v", err)
	}
	t.Log("TOC state lock accepts current enabled source and rejects stale, disabled, and unrelated source")
}

func TestWave13TOCStateEmptyCatalogue(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	user := mustSeedUser(t, tx)
	active, standby := seedSource(t, tx, user, "empty-active"), seedSource(t, tx, user, "empty-standby")
	book := seedBook(t, tx, user, active.ID, "empty-catalogue")
	chapters := NewChapterRepository()
	if _, err := chapters.ReplaceTOC(ctx, tx, user, book.ID, active.ID, buildTOC(1, false)); err != nil {
		t.Fatal(err)
	}
	items, err := chapters.ListWithOverrides(ctx, tx, user, book.ID, standby.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("empty standby directory: %d rows, error=%v", len(items), err)
	}
	t.Log("standby catalogue remains empty when the active source has chapters")
}
