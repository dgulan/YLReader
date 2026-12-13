//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/service"
)

func TestOPT04TOCRefreshMarkMatchesReturnedDirectory(t *testing.T) {
	trace := &resumeTOCTrace{ready: make(chan struct{}, 1), release: make(chan struct{}, 1)}
	defer close(trace.release)
	mock := mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("cached directory fixture must not fetch")
	}}
	ts, pool := newTestServerWithPool(t, mock, func(pool *pgxpool.Pool, deps *api.Deps) {
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = trace
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		deps.TOC = service.NewTOCService(traced, mock, sandbox.New(sandbox.Config{}, nil))
	})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	src := seedSource(t, pool, uid, "https://opt04-toc.example", "{}")
	code, book := createBook(t, base, token, "TOC revision", src, "https://opt04-toc.example/novel")
	if code != http.StatusCreated {
		t.Fatalf("create %d", code)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	old := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := old.Add(24 * time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume)
  VALUES ($1,$2,0,0,'Old chapter','old','https://opt04-toc.example/1','1',false)`, book.ID, src); err != nil {
		t.Fatal(err)
	}
	if tag, err := pool.Exec(ctx, `UPDATE book_source_mappings SET last_synced_at=$3 WHERE book_id=$1 AND source_id=$2`, book.ID, src, old); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("seed stamp %s %v", tag, err)
	}
	endpoint := base + "/books/" + book.ID.String() + "/chapters"
	check := func(r wave16Response, title string, want time.Time) {
		t.Helper()
		var list api.ChapterList
		if err := json.Unmarshal(r.body, &list); r.err != nil || err != nil || r.status != http.StatusOK || len(list.Items) != 1 || list.Total != 1 || list.Items[0].Title != title {
			t.Fatalf("unexpected directory=%s status=%d error=%v decode=%v", r.body, r.status, r.err, err)
		}
		if list.RefreshedAt == nil || !list.RefreshedAt.Equal(want) {
			t.Errorf("TOC freshness mismatch: chapter=%q time=%v want %v", title, list.RefreshedAt, want)
		}
	}
	trace.armed.Store(true)
	result := make(chan wave16Response, 1)
	go func() { result <- wave16HTTP(ctx, http.MethodGet, endpoint, token, nil) }()
	select {
	case <-trace.ready:
	case r := <-result:
		t.Fatalf("directory did not reach phase control: %s", r.body)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `UPDATE chapters SET title='New chapter' WHERE book_id=$1 AND source_id=$2`, book.ID, src); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE book_source_mappings SET last_synced_at=$3 WHERE book_id=$1 AND source_id=$2`, book.ID, src, fresh); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	trace.release <- struct{}{}
	select {
	case r := <-result:
		check(r, "Old chapter", old)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(wave16HTTP(ctx, http.MethodGet, endpoint, token, nil), "New chapter", fresh)
}
