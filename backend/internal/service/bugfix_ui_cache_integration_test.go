//go:build integration

package service

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

func TestBatch6YLB036FetchCoverStillCurrent(t *testing.T) {
	f := relocationSeed(t, 2)
	ctx := t.Context()
	execConsistencySQL(t, f.pool, "UPDATE books SET cover_url='https://fixture.invalid/cover.png' WHERE id=$1", f.book)
	calls := 0
	data := coverPixels(t, 24, 36)
	ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
		calls++
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: data}, nil
	})
	s := NewBookService(f.pool, nil, nil).WithFetcher(ft, nil)
	c, e := openCoverCache(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer func() { c.stop(); c.wg.Wait(); c.root.Close(); c.lock.Close() }()
	s.coverCache = c
	if _, _, e = s.FetchCover(ctx, f.user, f.book); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.FetchCover(ctx, f.user, f.book); e != nil || calls != 1 {
		t.Fatal("warm hit refetched", e, calls)
	}
	if _, _, e = s.FetchCover(ctx, uuid.New(), f.book); !errors.Is(e, repository.ErrNotFound) {
		t.Fatal("cross-owner accepted", e)
	}
	n := 0
	pool := consistencyPool(t, f.pool, &consistencyTracer{match: func(q string) bool { return strings.Contains(q, "FROM books WHERE user_id = $1 AND id = $2") }, start: func() {
		n++
		if n == 2 {
			execConsistencySQL(t, f.pool, "UPDATE books SET custom_cover_url='https://fixture.invalid/new.png' WHERE id=$1", f.book)
		}
	}})
	s2 := NewBookService(pool, nil, nil).WithFetcher(ft, nil)
	s2.coverCache = c
	if _, _, e = s2.FetchCover(ctx, f.user, f.book); !errors.Is(e, repository.ErrNotFound) || calls != 1 {
		t.Fatal("old warm cover survived revision validation", e, calls, n)
	}
	if n != 2 {
		t.Fatal("stillCurrent not executed", n)
	}
}
