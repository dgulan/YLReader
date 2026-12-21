//go:build integration

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"yreader/backend/internal/repository"
)

func TestWave14SourceDeleteVsSwitchAndRollback(t *testing.T) {
	f := relocationSeed(t, 4)
	ctx := t.Context()
	setup := func(query string, args ...any) {
		t.Helper()
		execConsistencySQL(t, f.pool, query, args...)
	}
	locked, unblock := make(chan struct{}), make(chan struct{})
	tracer := &consistencyTracer{
		match: func(query string) bool {
			return strings.Contains(query, "SELECT id FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE")
		},
		end: func() {
			close(locked)
			select {
			case <-unblock:
			case <-ctx.Done():
			}
		},
	}
	traced := consistencyPool(t, f.pool, tracer)
	done := make(chan error, 1)
	go func() {
		_, err := NewMappingService(traced).Switch(ctx, f.user, f.book, f.b, nil, true)
		done <- err
	}()
	select {
	case <-locked:
	case <-time.After(5 * time.Second):
		close(unblock)
		t.Fatal("switch did not reach its real book row lock")
	}
	deleteCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := NewSourceService(f.pool).Delete(deleteCtx, f.user, f.a)
	cancel()
	close(unblock)
	select {
	case switchErr := <-done:
		if switchErr != nil {
			t.Fatalf("concurrent read-only switch control: %v", switchErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("switch did not exit")
	}
	if !errors.Is(err, repository.ErrVersionConflict) {
		t.Errorf("delete must report conflict while mapping switch holds the book lock: %v", err)
	}

	// Force a late failure with a separate local-book reference. The owned
	// online detach must roll back when the unchanged FK/CHECK rejects deletion.
	setup(`INSERT INTO books(user_id,book_type,name,author,active_source_id,active_book_url)
		VALUES ($1,'local','Wave 14 rollback','fixture',$2,'https://fixture.invalid/local-reference')`, f.user, f.a)
	if err := NewSourceService(f.pool).Delete(ctx, f.user, f.a); err == nil {
		t.Fatal("late FK/CHECK failure did not abort delete")
	}
	online, err := repository.NewBookRepository().Get(ctx, f.pool, f.user, f.book)
	if err != nil || online.ActiveSourceID == nil || *online.ActiveSourceID != f.a || online.ActiveBookURL == nil {
		t.Fatalf("late failure did not roll back online detach: %+v %v", online, err)
	}
	if _, err := repository.NewSourceRepository().Get(ctx, f.pool, f.user, f.a); err != nil {
		t.Fatalf("late failure removed source: %v", err)
	}
	t.Log("confirmed switch book lock, bounded conflict and rollback of attempted online detach")
}
