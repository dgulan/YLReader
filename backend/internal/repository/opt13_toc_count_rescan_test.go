//go:build integration

package repository

import (
	"context"
	"github.com/jackc/pgx/v5"
	"strings"
	"testing"
	"yreader/backend/internal/repository/testutil"
)

type opt13TOCCountTrace struct {
	Querier
	countQueries int
}

func (q *opt13TOCCountTrace) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(strings.ToLower(sql), "count(*) from chapters") {
		q.countQueries++
	}
	return q.Querier.QueryRow(ctx, sql, args...)
}
func TestOPT13PublishedTOCDoesNotRescanChapterCount(t *testing.T) {
	tx := testutil.BeginTx(t, testutil.TestPool(t))
	uid := mustSeedUser(t, tx)
	src := seedSource(t, tx, uid, "tcnt")
	other := seedSource(t, tx, uid, "tcnt-other")
	book := seedBook(t, tx, uid, src.ID, "tcnt")
	ctx := t.Context()
	repo := NewChapterRepository()
	t.Run("empty_and_other_source", func(t *testing.T) {
		if n, e := repo.ReplaceTOC(ctx, tx, uid, book.ID, other.ID, buildTOC(2, false)); e != nil || n != 2 {
			t.Fatalf("other source %d %v", n, e)
		}
		if n, e := repo.ReplaceTOC(ctx, tx, uid, book.ID, src.ID, nil); e != nil || n != 0 {
			t.Fatalf("empty %d %v", n, e)
		}
		if n, e := repo.CountReadable(ctx, tx, uid, book.ID, other.ID); e != nil || n != 2 {
			t.Fatalf("other source changed %d %v", n, e)
		}
	})
	t.Run("multi_batch_with_volume_matches_database", func(t *testing.T) {
		w := &opt13TOCCountTrace{Querier: tx}
		in := buildTOC(1200, true)
		n, e := repo.ReplaceTOC(ctx, w, uid, book.ID, src.ID, in)
		if e != nil || n != 1200 {
			t.Fatalf("replace %d %v", n, e)
		}
		persisted, e := repo.CountReadable(ctx, tx, uid, book.ID, src.ID)
		if e != nil || persisted != n {
			t.Fatalf("persisted %d %v", persisted, e)
		}
		rows, e := repo.GetTOC(ctx, tx, uid, book.ID, src.ID)
		if e != nil || len(rows) != 1201 || !rows[0].IsVolume || rows[0].ChapterIndex != nil {
			t.Fatalf("rows %d %v", len(rows), e)
		}
		if in[0].BookID == book.ID || in[0].SourceID == src.ID {
			t.Fatal("caller rows modified")
		}
		if w.countQueries != 0 {
			t.Fatalf("OPT13_TOC_POSTWRITE_RESCAN: %d extra count statements", w.countQueries)
		}
	})
}
