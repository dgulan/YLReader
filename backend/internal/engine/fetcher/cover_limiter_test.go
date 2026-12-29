package fetcher

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

type recordingAdmissionStore struct {
	keys      []string
	intervals []time.Duration
	sourceHit bool
}

func (s *recordingAdmissionStore) Take(_ context.Context, key string, interval time.Duration) (time.Duration, error) {
	s.keys = append(s.keys, key)
	s.intervals = append(s.intervals, interval)
	return 0, nil
}

func (s *recordingAdmissionStore) TakeSource(context.Context, string, string, string, int, time.Duration, time.Duration) (time.Duration, error) {
	s.sourceHit = true
	return 0, nil
}

func (s *recordingAdmissionStore) ReleaseSource(context.Context, string, string) error { return nil }

func TestCoverImageRequestUsesDedicatedFastDomainBucket(t *testing.T) {
	store := &recordingAdmissionStore{}
	limiter := NewDomainLimiter(store)
	target, _ := url.Parse("https://cdn.example.com/cover/1.jpg")

	// Even if a source concurrency policy is present in context, cover image proxy
	// uses the dedicated cover bucket and does not consume HTML source slots.
	ctx := WithCoverImageRequest(WithSource(t.Context(), "src-1", "1"))
	rel, err := limiter.acquire(ctx, target)
	if err != nil {
		t.Fatalf("acquire cover image: %v", err)
	}
	if rel != nil {
		rel()
	}
	if store.sourceHit {
		t.Fatal("cover image request unexpectedly consumed book-source HTML slot")
	}
	if len(store.keys) != 1 || !strings.HasPrefix(store.keys[0], "yreader:fetch:cover-domain:v1:") {
		t.Fatalf("unexpected cover bucket key: %v", store.keys)
	}
	if store.intervals[0] != DefaultCoverDomainInterval {
		t.Fatalf("interval = %v, want %v", store.intervals[0], DefaultCoverDomainInterval)
	}

	// Normal requests still use the standard 500ms HTML domain bucket.
	rel, err = limiter.acquire(t.Context(), target)
	if err != nil {
		t.Fatalf("acquire normal request: %v", err)
	}
	if rel != nil {
		rel()
	}
	if len(store.keys) != 2 || !strings.HasPrefix(store.keys[1], "yreader:fetch:domain:v1:") {
		t.Fatalf("unexpected normal bucket key: %v", store.keys)
	}
	if store.intervals[1] != DefaultDomainInterval {
		t.Fatalf("interval = %v, want %v", store.intervals[1], DefaultDomainInterval)
	}
}
