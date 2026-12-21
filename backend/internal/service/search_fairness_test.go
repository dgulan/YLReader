package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

type searchFetchStart struct {
	request string
	release chan error
	budget  time.Duration
}

type fairSearchFetcher struct {
	started      chan searchFetchStart
	active, peak atomic.Int32
}

func (f *fairSearchFetcher) Get(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	active := f.active.Add(1)
	defer f.active.Add(-1)
	for peak := f.peak.Load(); active > peak; peak = f.peak.Load() {
		if f.peak.CompareAndSwap(peak, active) {
			break
		}
	}
	deadline, _ := ctx.Deadline()
	start := searchFetchStart{
		request: strings.TrimPrefix(strings.SplitN(target, ".invalid", 2)[0], "https://"),
		release: make(chan error, 1),
		budget:  time.Until(deadline),
	}
	f.started <- start
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-start.release:
		if err != nil {
			return nil, err
		}
	}
	return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(`<article><a href="/book">fixture</a></article>`)}, nil
}

func startFairSearch(ctx context.Context, svc *SearchService, user uuid.UUID, request string, count int) <-chan *SearchOutcome {
	sources := make([]*repository.BookSource, count)
	for i := range sources {
		sources[i] = &repository.BookSource{
			ID: uuid.New(), UserID: user, BookSourceURL: "https://" + request + ".invalid/",
			Rules: []byte(`{"searchUrl":"/search?q={{key}}","ruleSearch":{"bookList":"article","name":"a@text","bookUrl":"a@href"}}`),
		}
	}
	done := make(chan *SearchOutcome, 1)
	go func() {
		out := &SearchOutcome{}
		svc.searchSources(ctx, user, sources, "fixture", 1, 20, out, nil, nil)
		done <- out
	}()
	synctest.Wait()
	return done
}

func nextSearchFetch(t *testing.T, f *fairSearchFetcher) searchFetchStart {
	t.Helper()
	select {
	case start := <-f.started:
		return start
	default:
		t.Fatal("expected a source to start after releasing a slot")
		return searchFetchStart{}
	}
}

func fillSearchSlots(t *testing.T, f *fairSearchFetcher) []searchFetchStart {
	t.Helper()
	active := make([]searchFetchStart, searchConcurrency)
	for i := range active {
		active[i] = nextSearchFetch(t, f)
	}
	if f.active.Load() != 16 || f.peak.Load() != 16 || len(f.started) != 0 {
		t.Fatalf("single request active=%d peak=%d extra starts=%d, want exactly 16 slots", f.active.Load(), f.peak.Load(), len(f.started))
	}
	return active
}

func TestSearchAdmissionRotatesUsersAndRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := &fairSearchFetcher{started: make(chan searchFetchStart, 32)}
		svc := NewSearchService(nil, f, nil).WithHealth(nil)
		a, b := uuid.New(), uuid.New()
		startFairSearch(ctx, svc, a, "a1", 18)
		active := fillSearchSlots(t, f)
		startFairSearch(ctx, svc, a, "a2", 3)
		startFairSearch(ctx, svc, a, "a3", 2)
		startFairSearch(ctx, svc, b, "b", 2)
		for i, want := range []string{"a2", "b", "a3", "b"} {
			active[i].release <- nil
			synctest.Wait()
			got := nextSearchFetch(t, f).request
			t.Logf("release %d admitted request %s", i+1, got)
			if got != want {
				t.Fatalf("release %d admitted %s, want %s while A still has pending work", i+1, got, want)
			}
			if f.active.Load() != 16 || f.peak.Load() != 16 || len(f.started) != 0 {
				t.Fatalf("active=%d peak=%d extra starts=%d after one release", f.active.Load(), f.peak.Load(), len(f.started))
			}
		}
		cancel()
		assertSearchAdmissionIdle(t, svc)
	})
}

func TestSearchAdmissionCancelsQueuedAndActiveWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		f := &fairSearchFetcher{started: make(chan searchFetchStart, 32)}
		svc := NewSearchService(nil, f, nil).WithHealth(nil)
		activeCtx, cancelActive := context.WithCancel(ctx)
		active := startFairSearch(activeCtx, svc, uuid.New(), "active", 18)
		fillSearchSlots(t, f)
		queuedCtx, cancelQueued := context.WithCancel(ctx)
		queuedUser := uuid.New()
		queued := startFairSearch(queuedCtx, svc, queuedUser, "queued", 2)
		cancelQueued()
		assertSearchFailures(t, queued, 2, context.Canceled)
		if len(f.started) != 0 || f.active.Load() != 16 {
			t.Fatal("canceled queued work started a fetch or displaced an active task")
		}
		next := startFairSearch(ctx, svc, uuid.New(), "next", 1)
		cancelActive()
		assertSearchFailures(t, active, 18, context.Canceled)
		start := nextSearchFetch(t, f)
		if start.request != "next" || f.active.Load() != 1 {
			t.Fatalf("after cancellation started=%s active=%d", start.request, f.active.Load())
		}
		start.release <- nil
		synctest.Wait()
		if out := <-next; len(out.Groups) != 1 || len(out.Failures) != 0 || f.active.Load() != 0 {
			t.Fatalf("next request outcome=%+v active=%d", out, f.active.Load())
		}
		assertSearchAdmissionIdle(t, svc)
		reentered := startFairSearch(ctx, svc, queuedUser, "reentered", 1)
		start = nextSearchFetch(t, f)
		if start.request != "reentered" {
			t.Fatalf("idle admission started %s, want reentered", start.request)
		}
		start.release <- nil
		synctest.Wait()
		if out := <-reentered; len(out.Groups) != 1 || len(out.Failures) != 0 {
			t.Fatalf("previously canceled user could not reenter: %+v", out)
		}
		assertSearchAdmissionIdle(t, svc)
		t.Log("16 active fetches honored cancellation, 2 queued sources never fetched, canceled user could reenter an idle scheduler")
	})
}

func TestSearchAdmissionReleasesOnFailureAndTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		f := &fairSearchFetcher{started: make(chan searchFetchStart, 32)}
		svc := NewSearchService(nil, f, nil).WithHealth(nil)
		busy := startFairSearch(ctx, svc, uuid.New(), "busy", 16)
		active := fillSearchSlots(t, f)
		next := startFairSearch(ctx, svc, uuid.New(), "next", 1)

		time.Sleep(7 * time.Second) // The bubble clock advances without a wall-clock wait.
		upstream := errors.New("fixture upstream failure")
		active[0].release <- upstream
		synctest.Wait()
		start := nextSearchFetch(t, f)
		if start.request != "next" || start.budget != 8*time.Second {
			t.Fatalf("after 7s queued, request=%s execution budget=%s, want next with 8s", start.request, start.budget)
		}
		afterTimeout := startFairSearch(ctx, svc, uuid.New(), "after-timeout", 1)
		time.Sleep(time.Second)
		synctest.Wait()
		out := <-busy
		timeouts, failures := 0, 0
		for _, failure := range out.Failures {
			switch {
			case errors.Is(failure.Err, context.DeadlineExceeded):
				timeouts++
			case errors.Is(failure.Err, upstream):
				failures++
			}
		}
		if timeouts != 15 || failures != 1 || len(out.Groups) != 0 {
			t.Fatalf("timeouts=%d upstream failures=%d groups=%d", timeouts, failures, len(out.Groups))
		}
		reuse := nextSearchFetch(t, f)
		if reuse.request != "after-timeout" || f.active.Load() != 2 || f.peak.Load() != 16 {
			t.Fatalf("timeout slot reuse=%s active=%d peak=%d", reuse.request, f.active.Load(), f.peak.Load())
		}
		start.release <- nil
		reuse.release <- nil
		synctest.Wait()
		for _, completed := range []<-chan *SearchOutcome{next, afterTimeout} {
			if out := <-completed; len(out.Groups) != 1 || len(out.Failures) != 0 {
				t.Fatalf("successful search after slot release: %+v", out)
			}
		}
		if f.active.Load() != 0 {
			t.Fatalf("active fetches after completion=%d", f.active.Load())
		}
		assertSearchAdmissionIdle(t, svc)
		t.Log("7s queued left the full 8s execution budget; failure, 15 timeouts and success released their slots")
	})
}

func assertSearchAdmissionIdle(t *testing.T, svc *SearchService) {
	t.Helper()
	synctest.Wait()
	a := &svc.admission
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active != 0 || a.users.Len() != 0 || len(a.byID) != 0 {
		t.Fatalf("admission leaked active=%d queued users=%d indexed users=%d", a.active, a.users.Len(), len(a.byID))
	}
}

func assertSearchFailures(t *testing.T, done <-chan *SearchOutcome, count int, want error) {
	t.Helper()
	synctest.Wait()
	select {
	case out := <-done:
		if len(out.Groups) != 0 || len(out.Failures) != count {
			t.Fatalf("outcome=%+v, want %d failures", out, count)
		}
		for _, failure := range out.Failures {
			if !errors.Is(failure.Err, want) {
				t.Fatalf("failure=%v, want %v", failure.Err, want)
			}
		}
	default:
		t.Fatal("search did not return after cancellation")
	}
}
