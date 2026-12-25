package service

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

func TestBatch6YLB036HotCoverDoesNotWaitForProducers(t *testing.T) {
	c, e := openCoverCache(t.Context(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer func() { c.stop(); c.wg.Wait(); c.root.Close(); c.lock.Close() }()
	owner, book := uuid.New(), uuid.New()
	key := coverCacheKey(owner, book, []string{"rev1"})
	data := coverPixels(t, 24, 36)
	c.write(key, data)
	start := make(chan struct{}, 4)
	release := make(chan struct{})
	var wg sync.WaitGroup
	defer func() { close(release); wg.Wait() }()
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			_, _, _ = c.get(t.Context(), coverCacheKey(owner, uuid.New(), []string{"cold"}), func(ctx context.Context) ([]byte, string, error) {
				start <- struct{}{}
				select {
				case <-release:
					return data, "image/png", nil
				case <-ctx.Done():
					return nil, "", ctx.Err()
				}
			})
		})
	}
	for i := 0; i < 4; i++ {
		select {
		case <-start:
		case <-time.After(time.Second):
			t.Fatal("cold producers not occupied")
		}
	}
	if len(c.producers) != 4 {
		t.Fatal("network slots not saturated")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
	defer cancel()
	got, mime, e := c.get(ctx, key, func(context.Context) ([]byte, string, error) {
		t.Error("hot hit fetched upstream")
		return nil, "", errors.New("unexpected")
	})
	if e != nil || mime != "image/png" || !bytes.Equal(got, data) {
		t.Fatalf("saturated producer pool blocked hot hit: %v", e)
	}
	if len(c.producers) != 4 {
		t.Fatal("hot hit changed producer limit")
	}
	for _, other := range []string{coverCacheKey(uuid.New(), book, []string{"rev1"}), coverCacheKey(owner, book, []string{"rev2"})} {
		if b, _ := c.read(other); b != nil {
			t.Fatal("hot bytes crossed owner/version")
		}
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if _, _, e = c.get(cancelled, key, nil); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestBatch6YLB040RateLimitHealth(t *testing.T) {
	k, c, _ := ClassifySourceFailure(errors.Join(fetcher.ErrUpstreamError, fetcher.ErrRateLimit, context.DeadlineExceeded))
	if k != repository.FailureKindBlocked || c != "rate_limited" {
		t.Fatal(k, c)
	}
}
