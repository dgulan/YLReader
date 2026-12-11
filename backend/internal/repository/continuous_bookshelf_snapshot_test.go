//go:build integration

package repository

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/repository/testutil"
)

type continuousShelfStepRow struct {
	pgx.Row
	after func()
}

func (r continuousShelfStepRow) Scan(values ...any) error {
	err := r.Row.Scan(values...)
	if err == nil {
		r.after()
	}
	return err
}

type continuousShelfStep struct {
	Querier
	after func()
}

func (q continuousShelfStep) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return continuousShelfStepRow{Row: q.Querier.QueryRow(ctx, sql, args...), after: q.after}
}

func TestContinuousBookshelfSnapshot(t *testing.T) {
	ctx := t.Context()
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	user := mustSeedUser(t, tx)
	src := seedSource(t, tx, user, "snap")
	b := seedBook(t, tx, user, src.ID, "snap")
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user); err != nil {
			t.Error(err)
		}
	})
	r := NewBookshelfRepository()
	t.Run("empty-page-retains-total", func(t *testing.T) {
		got, total, err := r.ListPage(ctx, pool, user, BookshelfFilter{Limit: 20, Offset: 1})
		if err != nil || total != 1 || len(got) != 0 {
			t.Fatalf("empty page = %d/%d, err=%v", len(got), total, err)
		}
	})
	t.Run("concurrent-commit", func(t *testing.T) {
		writes := 0
		insert := func() {
			writes++
			seedBook(t, pool, user, src.ID, "snap-later")
		}
		got, total, err := r.ListPage(ctx, continuousShelfStep{Querier: pool, after: insert}, user, BookshelfFilter{Limit: 20})
		if err != nil {
			t.Fatal(err)
		}
		if writes == 0 {
			insert()
		}
		var saved int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM books WHERE user_id=$1", user).Scan(&saved); err != nil || saved != 2 || writes != 1 {
			t.Fatalf("independent read after concurrent commit = %d, writes=%d, err=%v", saved, writes, err)
		}
		t.Logf("independent read after concurrent commit = %d", saved)
		if total != 1 || len(got) != 1 || got[0].ID != b.ID {
			t.Fatalf("split bookshelf snapshot: rows=%d, total=%d, want pre-commit page and total of 1", len(got), total)
		}
	})
}
