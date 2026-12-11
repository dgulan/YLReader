//go:build integration

package repository

import (
	"context"
	"testing"

	"yreader/backend/internal/repository/testutil"
)

func TestOPT03SourceListConsistentPageTotal(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	ctx := t.Context()
	uid := mustSeedUser(t, tx)
	first := seedSource(t, tx, uid, "opt03-page-first")
	seedSource(t, tx, uid, "opt03-other")
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", uid); err != nil {
			t.Error(err)
		}
	})
	repo := NewSourceRepository()
	const query = "opt03-page"
	t.Run("empty page retains filtered total", func(t *testing.T) {
		rows, total, err := repo.List(ctx, pool, uid, SourceListFilter{Query: query, Offset: 10})
		if err != nil || total != 1 || rows == nil || len(rows) != 0 {
			t.Fatalf("empty page items=%v total=%d err=%v", rows, total, err)
		}
	})
	t.Run("a commit cannot split page from total", func(t *testing.T) {
		writes := 0
		later := func() { writes++; seedSource(t, pool, uid, "opt03-page-later") }
		stepped := continuousShelfStep{Querier: pool, after: later}
		rows, total, err := repo.List(ctx, stepped, uid, SourceListFilter{Query: query, Sort: "name_asc", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if writes == 0 {
			later()
		}
		var persisted int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM book_sources WHERE user_id=$1 AND book_source_name LIKE '%'||$2||'%'", uid, query).Scan(&persisted); err != nil || persisted != 2 || writes != 1 {
			t.Fatalf("independent read found %d, writes=%d, err=%v", persisted, writes, err)
		}
		if len(rows) != 1 || total != 1 || rows[0].ID != first.ID {
			t.Fatalf("split source list snapshot: items=%d total=%d, expected both to reflect the same read", len(rows), total)
		}
	})
}
