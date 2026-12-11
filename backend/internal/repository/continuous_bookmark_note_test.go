//go:build integration

package repository

import (
	"context"
	"testing"

	"yreader/backend/internal/repository/testutil"
)

func TestContinuousBookmarkNotesSurviveReadAndRollback(t *testing.T) {
	ctx := t.Context()
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	user := mustSeedUser(t, tx)
	src := seedSource(t, tx, user, "note-rollback")
	book := seedBook(t, tx, user, src.ID, "note-rollback")
	r := NewBookmarkRepository()
	b := &Bookmark{UserID: user, BookID: book.ID, ChapterIndex: 1, CharOffset: 13, ChapterTitle: "海边", Excerpt: ptr("第一行。"), Note: ptr("稍后重读")}
	if err := r.Create(ctx, tx, b); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user); err != nil {
			t.Error(err)
		}
	})
	read := func(t *testing.T) {
		t.Helper()
		var storedNote string
		if err := pool.QueryRow(ctx, "SELECT note FROM bookmarks WHERE id=$1", b.ID).Scan(&storedNote); err != nil || storedNote != *b.Note {
			t.Fatalf("separate SQL note read = %q; err=%v", storedNote, err)
		}
		list, err := r.ListByBook(ctx, pool, user, book.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("list: len=%d; err=%v", len(list), err)
		}
		got := list[0]
		if got.ID != b.ID || got.ChapterIndex != b.ChapterIndex || got.CharOffset != b.CharOffset || got.ChapterTitle != b.ChapterTitle || got.Excerpt == nil || *got.Excerpt != *b.Excerpt {
			t.Fatalf("ordinary bookmark fields did not round trip: %+v", got)
		}
		if got.Note == nil || *got.Note != storedNote {
			t.Errorf("repository lost committed note while mapping list results: %v", got.Note)
		}
	}
	t.Run("after-commit", read)
	t.Run("after-delete-rollback", func(t *testing.T) {
		tx := testutil.BeginTx(t, pool)
		if err := r.Delete(ctx, tx, user, b.ID); err != nil {
			t.Fatal(err)
		}
		inside, err := r.ListByBook(ctx, tx, user, book.ID)
		if err != nil || len(inside) != 0 {
			t.Fatalf("delete did not take effect inside transaction: len=%d; err=%v", len(inside), err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		read(t)
	})
}
