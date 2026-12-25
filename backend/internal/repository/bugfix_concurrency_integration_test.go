//go:build integration

package repository

import (
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"testing"
	"yreader/backend/internal/repository/testutil"
)

func TestBatch5YLB033InsertDuplicate(t *testing.T) {
	pool := testutil.TestPool(t)
	tx := testutil.BeginTx(t, pool)
	u := testutil.SeedUser(t, tx)
	s, b := uuid.New(), uuid.New()
	ctx := t.Context()
	if _, e := tx.Exec(ctx, `INSERT INTO book_sources(id,user_id,book_source_url,book_source_name) VALUES($1,$2,'https://fixture.invalid','fixture')`, s, u); e != nil {
		t.Fatal(e)
	}
	if _, e := tx.Exec(ctx, `INSERT INTO books(id,user_id,book_type,name,author,active_source_id,active_book_url) VALUES($1,$2,'online','fixture','author',$3,'https://fixture.invalid/book')`, b, u, s); e != nil {
		t.Fatal(e)
	}
	a, z := int32(0), int32(1)
	_, e := NewChapterRepository().ReplaceTOC(ctx, tx, u, b, s, []Chapter{{ChapterIndex: &a, SortOrder: 0, Title: "alpha", URL: "https://fixture.invalid/same", URLHash: "same"}, {ChapterIndex: &z, SortOrder: 1, Title: "beta", URL: "https://fixture.invalid/same", URLHash: "same"}})
	var pg *pgconn.PgError
	if !errors.As(e, &pg) || pg.Code != "23505" || !errors.Is(e, ErrDuplicate) {
		t.Fatal("expected wrapped duplicate", e)
	}
}
