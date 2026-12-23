//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	for _, name := range []string{"Update", "UpdateVersioned"} {
		t.Run(name, func(t *testing.T) {
			pool := testutil.TestPool(t)
			tx := testutil.BeginTx(t, pool)
			ctx := t.Context()
			user, peer := mustSeedUser(t, tx), mustSeedUser(t, tx)
			repo := NewSourceRepository()
			first, second := seedSource(t, tx, user, "first"), seedSource(t, tx, user, "second")
			peerSource := seedSource(t, tx, peer, "peer-only")
			read := func() *BookSource {
				t.Helper()
				got, err := repo.Get(ctx, tx, user, first.ID)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			method := repo.Update
			if name == "UpdateVersioned" {
				method = repo.UpdateVersioned
			}
			if _, err := tx.Exec(ctx, `UPDATE book_sources SET respond_time=34,failure_count=1,
				last_checked_at=now(),last_success_at=now() WHERE id=$1 AND user_id=$2`, first.ID, user); err != nil {
				t.Fatal(err)
			}
			before := read()
			legit := *first // intentionally carries stale health fields
			legit.BookSourceURL, legit.BookSourceName = peerSource.BookSourceURL, "edited"
			if err := method(ctx, tx, &legit, before.Version); err != nil {
				t.Fatal(err)
			}
			current := read()
			if current.Version != before.Version+1 || current.BookSourceURL != peerSource.BookSourceURL || current.BookSourceName != "edited" ||
				current.RespondTime != 34 || current.FailureCount != 1 ||
				current.LastCheckedAt == nil || !current.LastCheckedAt.Equal(*before.LastCheckedAt) ||
				current.LastSuccessAt == nil || !current.LastSuccessAt.Equal(*before.LastSuccessAt) {
				t.Fatalf("normal edit lost persisted config or health state: %+v", current)
			}
			bad := *current
			bad.BookSourceURL = second.BookSourceURL
			for _, rejection := range []struct {
				label   string
				in      BookSource
				version int64
			}{
				{"stale", bad, before.Version},
				{"missing", BookSource{ID: uuid.New(), UserID: user}, current.Version},
				{"invisible", BookSource{ID: first.ID, UserID: peer}, current.Version},
			} {
				if err := method(ctx, tx, &rejection.in, rejection.version); !errors.Is(err, ErrVersionConflict) {
					t.Fatalf("%s: %v", rejection.label, err)
				}
			}
			savepoint, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			collision := method(ctx, savepoint, &bad, current.Version)
			if err := savepoint.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(collision, ErrDuplicate) {
				t.Errorf("same-tenant collision lacks ErrDuplicate: %v", collision)
			}
			if got := read(); !reflect.DeepEqual(got, current) {
				t.Fatal("rejected edit changed ID, configuration, version, or telemetry")
			}
			// Use independent SQL to witness the constraint, not the production
			// error wrapper's implementation choice.
			sql, err := tx.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, raw := sql.Exec(ctx, "UPDATE book_sources SET book_source_url=$1 WHERE user_id=$2 AND id=$3", bad.BookSourceURL, user, first.ID)
			if err := sql.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			var pgErr *pgconn.PgError
			if !errors.As(raw, &pgErr) || pgErr.Code != "23505" || pgErr.ConstraintName != "uq_book_sources_user_url" {
				t.Fatalf("expected real unique-URL constraint: %v", raw)
			}
			t.Logf("same-tenant 23505/%s mapped=%t; version=%d; health=%d/%d checked_at and success_at retained",
				pgErr.ConstraintName, errors.Is(collision, ErrDuplicate), current.Version, current.RespondTime, current.FailureCount)

			for _, original := range []error{
				&pgconn.PgError{Code: "23505", ConstraintName: "book_sources_pkey"},
				&pgconn.PgError{Code: "23514", ConstraintName: "uq_book_sources_user_url"},
				context.Canceled,
			} {
				if got := method(ctx, sourceEditErrorQuery{err: original}, &bad, current.Version); got != original {
					t.Errorf("non-target errors must pass through unchanged: got %v want %v", got, original)
				}
			}
		})
	}
}

type sourceEditErrorQuery struct {
	Querier
	err error
}

func (q sourceEditErrorQuery) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, q.err
}

func (q sourceEditErrorQuery) QueryRow(context.Context, string, ...any) pgx.Row { return q }

func (q sourceEditErrorQuery) Scan(...any) error { return q.err }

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
	claim := claimTestJob(t, ctx, repo, tx, job, "historical-success-test")
	if err := repo.MarkSucceeded(ctx, tx, job.ID, 100, map[string]any{"total": 3}, claim); err != nil {
		t.Fatalf("real claimant could not complete the job: %v", err)
	}
	succeeded := readJobTestRow(t, ctx, repo, tx, user, job.ID)
	if succeeded.Status != "succeeded" || succeeded.Progress != 100 || succeeded.FinishedAt == nil ||
		succeeded.Result == nil || succeeded.ErrorCode != nil || succeeded.ErrorMessage != nil {
		t.Fatalf("successful write did not persist the expected terminal row: %+v", succeeded)
	}
	if err := repo.CheckClaim(ctx, tx, claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("successful terminal row still grants execution: %v", err)
	}
	if err := repo.MarkFailed(ctx, tx, job.ID, "internal_error", "synthetic late failure", claim); !errors.Is(err, ErrJobOwnership) {
		t.Fatalf("late failure with formerly valid claim: %v", err)
	}
	assertJobTestRowUnchanged(t, ctx, repo, tx, succeeded)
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
