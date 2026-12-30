//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

type consistencyQueryKey struct{}

type consistencyTracer struct {
	match   func(string) bool
	start   func()
	end     func()
	onError func(error)
	count   int
}

func (tr *consistencyTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if !tr.match(query.SQL) {
		return ctx
	}
	tr.count++
	if tr.start != nil {
		tr.start()
	}
	return context.WithValue(ctx, consistencyQueryKey{}, true)
}

func (tr *consistencyTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if ctx.Value(consistencyQueryKey{}) != true {
		return
	}
	if data.Err != nil && tr.onError != nil {
		tr.onError(data.Err)
	}
	if data.Err == nil && tr.end != nil {
		tr.end()
	}
}

func consistencyPool(t *testing.T, base *pgxpool.Pool, tr *consistencyTracer) *pgxpool.Pool {
	t.Helper()
	cfg := base.Config().Copy()
	cfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func execConsistencySQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestCacheJobCatalogueSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name           string
		from, to       int
		total, skipped int64
	}{
		{"old_catalogue", 1, 5, 3, 2},
		{"new_catalogue", 1, 5, 0, 5},
		{"refresh_after_range_statement", 1, 5, 3, 2},
		{"empty_after_enqueue", 1, 5, 0, 5},
		{"sparse_and_volume", 1, 5, 2, 2},
		{"sparse_range_empty", 1, 1, 0, 0},
		{"entirely_after_tail", 6, 8, 0, 3},
		{"unbounded", 1, 5, 3, 0},
		{"maximum_index", math.MaxInt32, math.MaxInt32, 1, 0},
		{"maximum_width_empty", 0, math.MaxInt32, 0, int64(math.MaxInt32) + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := relocationSeed(t, 4)
			ctx := t.Context()
			tr := &consistencyTracer{match: func(sql string) bool { return strings.Contains(sql, "AND ($4::int IS NULL") }}
			pool := consistencyPool(t, f.pool, tr)
			fetch := wave08Fetcher(func(_ context.Context, addr string) (*fetcher.Response, error) {
				return &fetcher.Response{StatusCode: 200, FinalURL: addr, Body: []byte("<p>fixture</p>")}, nil
			})
			execConsistencySQL(t, pool, `UPDATE book_sources SET rules='{"ruleContent":{"content":"p@text"}}' WHERE id=$1`, f.b)
			wp := NewWorkerPool(pool, 1, nil)
			jobs := NewJobService(pool, NewContentService(pool, fetch, nil, cache.NewMemory(), nil, nil), wp, nil)
			wp.SetExecuteFunc(jobs.ExecuteJob)
			bad := -1
			if _, err := jobs.CacheBook(ctx, f.user, f.book, CacheBookInput{FromChapter: &bad}); !errors.Is(err, repository.ErrInvalidArgument) {
				t.Fatalf("invalid range: %v", err)
			}
			reversedFrom, reversedTo := 2, 1
			if _, err := jobs.CacheBook(ctx, f.user, f.book, CacheBookInput{FromChapter: &reversedFrom, ToChapter: &reversedTo}); !errors.Is(err, repository.ErrInvalidArgument) {
				t.Fatalf("reversed range: %v", err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE user_id=$1`, f.user).Scan(&count); err != nil || count != 0 {
				t.Fatalf("invalid range queued %d jobs: %v", count, err)
			}
			input := CacheBookInput{FromChapter: &tc.from, ToChapter: &tc.to, SourceID: &f.b}
			if tc.name == "unbounded" {
				input.ToChapter = nil
			}
			job, err := jobs.CacheBook(ctx, f.user, f.book, input)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := jobs.CacheBook(ctx, f.user, f.book, input); !errors.Is(err, ErrJobActive) {
				t.Fatalf("duplicate: %v", err)
			}
			makeChapter := func(index int32) repository.Chapter {
				return repository.Chapter{ChapterIndex: &index, SortOrder: 0, Title: "Fixture",
					URL: "https://fixture.invalid/chapter", URLHash: strings.Repeat("a", 64)}
			}
			replace := func(chapters ...repository.Chapter) {
				t.Helper()
				tx, err := f.pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(ctx)
				if _, err := repository.NewChapterRepository().ReplaceTOC(ctx, tx, f.user, f.book, f.b, chapters); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "new_catalogue":
				replace(makeChapter(0))
			case "refresh_after_range_statement":
				tr.end = func() {
					replace(makeChapter(0))
					t.Log("separate connection committed ReplaceTOC at the end of the catalogue read")
				}
			case "empty_after_enqueue", "maximum_width_empty":
				replace()
			case "sparse_and_volume", "sparse_range_empty":
				execConsistencySQL(t, f.pool, `UPDATE chapters SET is_volume=true, chapter_index=NULL
					WHERE book_id=$1 AND source_id=$2 AND chapter_index=1`, f.book, f.b)
			case "maximum_index":
				replace(makeChapter(math.MaxInt32))
			}
			// Raw status writes or a job ID alone must not confer execution authority.
			if err := jobs.ExecuteJob(ctx, job.ID); !errors.Is(err, repository.ErrJobOwnership) {
				t.Fatalf("unclaimed execution: %v", err)
			}
			// A synchronous real WorkerPool claim exercises the normal execution
			// entrypoint and waits for its heartbeat without racing the catalogue tracer.
			if !wp.executeNext(ctx) {
				t.Fatal("worker did not claim the queued catalogue job")
			}
			final, err := jobs.jobs.GetByID(ctx, pool, f.user, job.ID)
			if err != nil || final.Result == nil || final.Status != "succeeded" {
				t.Fatalf("finished job: %+v %v", final, err)
			}
			var result struct {
				Total     int64  `json:"total"`
				Attempted int64  `json:"attempted"`
				Succeeded int64  `json:"succeeded"`
				Skipped   int64  `json:"skipped_out_of_range"`
				Source    string `json:"target_source_id"`
			}
			if err := json.Unmarshal(*final.Result, &result); err != nil {
				t.Fatal(err)
			}
			if result.Total != tc.total || result.Attempted != tc.total || result.Succeeded != tc.total ||
				result.Skipped != tc.skipped || result.Total+result.Skipped > int64(tc.to)-int64(tc.from)+1 ||
				result.Source != f.b.String() || tr.count != 1 {
				t.Fatalf("range %d..%d persisted=%s, catalogue reads=%d", tc.from, tc.to, *final.Result, tr.count)
			}
			t.Logf("%s from=%d upper=%v persisted=%s", tc.name, tc.from, input.ToChapter != nil, *final.Result)
			if tc.name == "old_catalogue" {
				other := relocationSeed(t, 5)
				for _, scope := range [][3]uuid.UUID{{other.user, f.book, f.b}, {f.user, other.book, f.b}, {f.user, f.book, other.b}} {
					rows, last, err := repository.NewChapterRepository().ListByBookSourceRangeWithLastIndex(ctx, f.pool, scope[0], scope[1], scope[2], &tc.from, tc.to)
					if err != nil || len(rows) != 0 || last != -1 {
						t.Fatalf("catalogue scope leaked: len=%d last=%d err=%v", len(rows), last, err)
					}
				}
			}
		})
	}
}

func TestImportPreviewSavepointIsolation(t *testing.T) {
	pool := testutil.TestPool(t)
	user := seedUserForServiceTest(t, pool)
	ctx := t.Context()
	var state string
	tracer := &consistencyTracer{
		match: func(sql string) bool { return strings.Contains(sql, "INSERT INTO book_sources") },
		onError: func(err error) {
			var pgError *pgconn.PgError
			if errors.As(err, &pgError) {
				state = pgError.Code
			}
		},
	}
	svc := NewSourceService(consistencyPool(t, pool, tracer))
	entry := func(name, host string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"bookSourceUrl":"https://%s.invalid","bookSourceName":%q}`, host, name))
	}
	nul := json.RawMessage(`{"bookSourceUrl":"https://nul.invalid","bookSourceName":"bad\u0000name"}`)
	sources := []json.RawMessage{nul, entry("First", "first"), entry("Second", "second")}
	countSources := func(expected int) {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM book_sources WHERE user_id=$1`, user).Scan(&count); err != nil || count != expected {
			t.Fatalf("stored %d, expected %d: %v", count, expected, err)
		}
	}
	preview := repository.ImportOptions{DryRun: true}
	report, err := svc.Import(ctx, user, sources, preview)
	if err != nil || report.Success != 2 || report.Failed != 1 || report.Failures[0].Index != 0 ||
		report.Failures[0].Message != "internal error" || state != "22021" {
		t.Fatalf("preview %+v %v", report, err)
	}
	countSources(0)
	t.Logf("NUL preview SQLSTATE=%s successes=%d failures=%d stored=0", state, report.Success, report.Failed)

	report, err = svc.Import(ctx, user, sources, repository.ImportOptions{})
	if err != nil || report.Success != 2 || report.Failed != 1 {
		t.Fatalf("live report %+v %v", report, err)
	}
	countSources(2)
	conflicts := []json.RawMessage{json.RawMessage(`{}`), entry("New", "new"), entry("Duplicate", "new"),
		entry("First overwrite", "first"), entry("Second overwrite", "first")}
	report, err = svc.Import(ctx, user, conflicts, preview)
	if err != nil || report.Success != 1 || report.Skipped != 3 || report.Failed != 1 ||
		len(report.Duplicates) != 1 || report.Duplicates[0].Name != "First" {
		t.Fatalf("skip %+v %v", report, err)
	}
	report, err = svc.Import(ctx, user, conflicts, repository.ImportOptions{DryRun: true, Overwrite: "update"})
	if err != nil || report.Success != 1 || report.Updated != 3 || report.Failed != 1 {
		t.Fatalf("overwrite %+v %v", report, err)
	}
	countSources(2)
	var name string
	if err := pool.QueryRow(ctx, `SELECT book_source_name FROM book_sources WHERE user_id=$1 AND book_source_url='https://first.invalid'`, user).Scan(&name); err != nil || name != "First" {
		t.Fatalf("preview overwrite persisted %q: %v", name, err)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	tr := &consistencyTracer{
		match: func(sql string) bool { return strings.HasPrefix(sql, "release savepoint") },
		end:   cancel,
	}
	report, err = NewSourceService(consistencyPool(t, pool, tr)).Import(cancelCtx, user, []json.RawMessage{entry("Interrupted", "interrupted")}, preview)
	if report != nil || !errors.Is(err, context.Canceled) || tr.count != 1 {
		t.Fatalf("cancel after savepoint release: report=%+v err=%v count=%d", report, err, tr.count)
	}
	countSources(2)
}

type importSavepointFault struct {
	pgx.Tx
	child                                               pgx.Tx
	execErr, beginErr, scanErr, rollbackErr, releaseErr error
}

func (tx importSavepointFault) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, tx.execErr
}
func (tx importSavepointFault) Begin(context.Context) (pgx.Tx, error)            { return tx.child, tx.beginErr }
func (tx importSavepointFault) QueryRow(context.Context, string, ...any) pgx.Row { return tx }
func (tx importSavepointFault) Scan(...any) error                                { return tx.scanErr }
func (tx importSavepointFault) Commit(context.Context) error                     { return tx.releaseErr }
func (tx importSavepointFault) Rollback(context.Context) error                   { return tx.rollbackErr }

func TestImportPreviewSavepointErrors(t *testing.T) {
	fault := errors.New("savepoint unavailable")
	itemErr := errors.New("item SQL failure")
	for _, tc := range []struct {
		name string
		want string
		tx   importSavepointFault
	}{
		{"advisory lock", "lock source import preview", importSavepointFault{execErr: fault}},
		{"start", "start", importSavepointFault{beginErr: fault}},
		{"roll back", "roll back", importSavepointFault{child: importSavepointFault{scanErr: itemErr, rollbackErr: fault}}},
		{"release", "release", importSavepointFault{child: importSavepointFault{releaseErr: fault}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := []json.RawMessage{json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid","bookSourceName":"entry"}`)}
			report, err := repository.NewImportExportRepository().Import(t.Context(), tc.tx, uuid.New(), entries, repository.ImportOptions{DryRun: true})
			if report != nil || !errors.Is(err, fault) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("unexpected report=%+v, error=%v", report, err)
			}
			if tc.name == "roll back" && !errors.Is(err, itemErr) {
				t.Fatalf("lost item error: %v", err)
			}
		})
	}
}
