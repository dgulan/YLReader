//go:build integration

package repository

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/repository/testutil"
)

type opt13BookmarkListSQL struct {
	Querier
	sql  string
	args []any
}

func (c *opt13BookmarkListSQL) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	c.sql, c.args = query, args
	return c.Querier.Query(ctx, query, args...)
}
func TestOPT13BookmarkOrderUsesUniquePositionIndex(t *testing.T) {
	ctx := t.Context()
	tx := testutil.BeginTx(t, testutil.TestPool(t))
	user := mustSeedUser(t, tx)
	src := seedSource(t, tx, user, "opt13-bookmarks")
	book := seedBook(t, tx, user, src.ID, "opt13-bookmarks")
	other := seedBook(t, tx, user, src.ID, "opt13-bookmarks-other")
	if _, err := tx.Exec(ctx, `INSERT INTO bookmarks(user_id,book_id,chapter_index,char_offset,chapter_title,note,created_at)
 SELECT $1,$2,i/4,i%4,'第 '||i,'书签 '||i,now()-(i * interval '1 second')
 FROM generate_series(0,799) AS i ORDER BY i DESC`, user, book.ID); err != nil {
		t.Fatal(err)
	}
	r := NewBookmarkRepository()
	srcq := &opt13BookmarkListSQL{Querier: tx}
	t.Run("exact_position_order_and_empty_other_book", func(t *testing.T) {
		got, err := r.ListByBook(ctx, srcq, user, book.ID)
		if err != nil || len(got) != 800 {
			t.Fatalf("length %d err %v", len(got), err)
		}
		for i, row := range got {
			if row.ChapterIndex != int32(i/4) || row.CharOffset != int32(i%4) || row.Note == nil || row.BookID != book.ID {
				t.Fatalf("wrong order or record at %d: %+v", i, row)
			}
		}
		missing, err := r.ListByBook(ctx, tx, user, other.ID)
		if err != nil || !reflect.DeepEqual(missing, []*Bookmark{}) {
			t.Fatalf("wrong other-book scope %v %v", missing, err)
		}
	})
	t.Run("ordered_index_can_serve_qualified_query", func(t *testing.T) {
		if srcq.sql == "" {
			_, err := r.ListByBook(ctx, srcq, user, book.ID)
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan=off; SET LOCAL enable_bitmapscan=off`); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(ctx, "EXPLAIN (COSTS OFF) "+srcq.sql, srcq.args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		plan := b.String()
		t.Log(plan)
		if strings.Contains(plan, "Sort") || !strings.Contains(plan, "uq_bookmarks_user_book_chapter_offset") {
			t.Fatalf("OPT13_BOOKMARK_ORDER_INDEX: expected ordered position index, got %s", plan)
		}
	})
}
