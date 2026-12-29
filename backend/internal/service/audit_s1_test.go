package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAuditS1SearchCoverAllowlistBoundsAndTTL(t *testing.T) {
	bs := NewBookService(nil, nil, nil)
	u1, u2 := uuid.New(), uuid.New()
	s1 := uuid.New()
	target := "https://img.example.com/cover.jpg"

	if bs.isAllowedFastSearchCover(u1, s1, target) {
		t.Fatal("unregistered cover must not be allowed for fast bucket")
	}
	bs.AllowSearchCover(u1, s1, target)
	if !bs.isAllowedFastSearchCover(u1, s1, target) {
		t.Fatal("registered cover should be allowed for fast bucket")
	}
	if bs.isAllowedFastSearchCover(u2, s1, target) {
		t.Fatal("other user must not inherit search cover allowance")
	}

	// Expired permit is evicted and denied.
	bs.searchCoversMu.Lock()
	bs.searchCoverAllow[searchCoverPermitKey{userID: u1, sourceID: s1, target: target}] = time.Now().Add(-time.Second)
	bs.searchCoversMu.Unlock()
	if bs.isAllowedFastSearchCover(u1, s1, target) {
		t.Fatal("expired permit must not be allowed")
	}
}

func TestAuditS1WorkerPoolStopAcceptingHaltsClaims(t *testing.T) {
	wp := NewWorkerPool(nil, 1, nil)
	wp.SetExecuteFunc(func(context.Context, uuid.UUID) error { return nil })
	wp.StopAccepting()
	// executeNext must return false immediately without touching nil pool.
	if wp.executeNext(context.Background()) {
		t.Fatal("executeNext must not claim after StopAccepting")
	}
}
