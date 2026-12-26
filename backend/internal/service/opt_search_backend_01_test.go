package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"yreader/backend/internal/engine/sandbox"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

func TestOptSearchHealthFirstStreaming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		user := uuid.New()
		sources := make([]*repository.BookSource, 17)
		for i := range sources {
			sources[i] = &repository.BookSource{ID: uuid.New(), UserID: user, Weight: 1, FailureCount: 3, BookSourceURL: fmt.Sprintf("https://slow%d.invalid/", i), Rules: []byte(`{"searchUrl":"/search?q={{key}}","ruleSearch":{"bookList":"article","name":"a@text","bookUrl":"a@href"}}`)}
		}
		fast := sources[16]
		fast.BookSourceURL = "https://fast.invalid/"
		fast.FailureCount = 0
		fast.RespondTime = 10
		f := &fairSearchFetcher{started: make(chan searchFetchStart, 17)}
		svc := NewSearchService(nil, f, nil).WithHealth(nil)
		done := make(chan *SearchOutcome, 1)
		groups := make(chan GroupResult, 17)
		go func() {
			o := &SearchOutcome{}
			svc.searchSources(ctx, user, sources, "fixture", 1, 20, o, func(g GroupResult) { groups <- g }, nil)
			done <- o
		}()
		synctest.Wait()
		starts := fillSearchSlots(t, f)
		fastIndex := -1
		for i, s := range starts {
			if s.request == "fast" {
				fastIndex = i
			}
		}
		if fastIndex < 0 {
			cancel()
			<-done
			t.Fatal("healthy fast source blocked behind 16 failed slow sources")
		}
		starts[fastIndex].release <- nil
		synctest.Wait()
		select {
		case g := <-groups:
			if g.SourceID != fast.ID {
				t.Fatalf("first group=%v", g.SourceID)
			}
		default:
			t.Fatal("healthy result not streamed before slow source release")
		}
		next := nextSearchFetch(t, f)
		failure := errors.New("fixture slow-source failure")
		for i, s := range starts {
			if i != fastIndex {
				s.release <- failure
			}
		}
		next.release <- failure
		synctest.Wait()
		o := <-done
		if len(o.Groups) != 1 || len(o.Failures) != 16 || f.peak.Load() != 16 {
			t.Fatalf("out=%+v peak=%d", o, f.peak.Load())
		}
		seen := map[uuid.UUID]bool{fast.ID: true}
		for _, x := range o.Failures {
			if seen[x.SourceID] || !errors.Is(x.Err, failure) {
				t.Fatalf("incorrect failure: %+v", x)
			}
			seen[x.SourceID] = true
		}
		if len(seen) != len(sources) {
			t.Fatalf("coverage=%d", len(seen))
		}
		assertSearchAdmissionIdle(t, svc)
		t.Log("healthy first group while 15 slow blocked, 17/17 dispatched, 16 exact failures, peak slots=16")
	})
}

func TestOptSearchBookTitleRelevance(t *testing.T) {
	for _, tc := range []struct {
		title, key string
		want       int
	}{
		{"《诡秘之主》", "诡秘之主", 4}, {"诡秘之主", "《诡秘之主》", 4},
		{"《残缺", "残缺", 2}, {"《》", "《》", 4}, {"其他", "《》", 0},
		{"《 《诡秘之主》 》", "诡秘之主", 4},
		{"《A》《B》", "a》《b", 2}, {"《A《B》", "a《b", 2}, {"《 》", "《 》", 4},
	} {
		if got := searchRelevance(BookItem{Name: tc.title}, foldSearchText(tc.key)); got != tc.want {
			t.Errorf("title=%q key=%q got=%d want=%d", tc.title, tc.key, got, tc.want)
		}
	}
}

var _ Fetcher = optSearchFetcherFunc(nil)

type optSearchFetcherFunc func(context.Context, string, http.Header) (*fetcher.Response, error)

func (f optSearchFetcherFunc) Get(ctx context.Context, url string, h http.Header) (*fetcher.Response, error) {
	return f(ctx, url, h)
}

func TestOptSearchDeterministicOrder(t *testing.T) {
	// The table is already in contractual order, then reverse it to check a
	// nontrivial permutation and exact caller ownership.
	type spec struct {
		failures, weight, ms int32
		updated              int
	}
	specs := []spec{{-1, 10, 1, 0}, {0, 9, 5, 0}, {0, 9, 10, 0}, {0, 9, 0, 2}, {0, 9, -1, 1}, {0, 9, 0, 1}, {0, 8, 1, 0}, {1, 100, 0, 0}, {2, 1000, 1, 0}, {3, 10000, 1, 0}, {4, 99999, 1, 0}}
	expected := make([]preparedSearchSource, len(specs))
	for i, x := range specs {
		expected[i] = preparedSearchSource{source: &repository.BookSource{ID: uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", i+1)), FailureCount: x.failures, Weight: x.weight, RespondTime: x.ms, UpdatedAt: time.Unix(int64(x.updated), 0)}}
	}
	in := slices.Clone(expected)
	slices.Reverse(in)
	snapshot := slices.Clone(in)
	got := orderSearchSources(in)
	if !slices.Equal(got, expected) {
		for _, x := range got {
			t.Logf("%v", x.source)
		}
		t.Fatal("incorrect tier/failure/weight/speed/freshness/id order")
	}
	if !slices.Equal(in, snapshot) {
		t.Fatal("caller slice reordered")
	}
	got[0] = preparedSearchSource{}
	if !slices.Equal(in, snapshot) {
		t.Fatal("sorted slice aliases caller")
	}
}

type optSearchHealthStore struct {
	failedID uuid.UUID
	code     string
	success  int
}

func (h *optSearchHealthStore) RecordSuccess(_ context.Context, _, _ uuid.UUID, _ int32) error {
	h.success++
	return nil
}
func (h *optSearchHealthStore) RecordFailure(_ context.Context, _, id uuid.UUID, _, code, _ string, _ time.Duration) error {
	h.failedID = id
	h.code = code
	return nil
}
func TestOptSearchPreparedRulesAndExplicitFailure(t *testing.T) {
	user, id := uuid.New(), uuid.New()
	src := &repository.BookSource{ID: id, UserID: user, BookSourceURL: "https://fixture.invalid/", Rules: []byte(`{"searchUrl":"/search?q={{key}}","ruleSearch":{"bookList":"article","name":"a@text","bookUrl":"a@href"}}`)}
	health := &optSearchHealthStore{}
	fetched := 0
	svc := NewSearchService(nil, optSearchFetcherFunc(func(ctx context.Context, url string, _ http.Header) (*fetcher.Response, error) {
		fetched++
		if !strings.Contains(url, "/search?q=fixture") {
			t.Errorf("unexpected target %q", url)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > searchSourceTimeout {
			t.Error("probe missing 8s budget")
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte(`<article><a href="/book">fixture</a></article>`)}, nil
	}), nil).WithHealth(NewSourceHealthServiceWithStore(health, nil))
	prep := prepareSearchSource(src)
	// Synthetic proof that dispatch uses the already-decoded rule snapshot:
	// replace raw bytes AFTER preparing; any redundant parse would fail.
	src.Rules = []byte(`{}`)
	out := &SearchOutcome{}
	svc.searchPreparedSources(t.Context(), user, []preparedSearchSource{prep}, "fixture", 1, 20, out, nil, nil)
	if len(out.Groups) != 1 || len(out.Groups[0].Items) != 1 || len(out.Failures) != 0 || fetched != 1 || health.success != 1 {
		t.Fatalf("preparsed snapshot failed: %+v", out)
	}
	out = &SearchOutcome{}
	svc.searchSources(t.Context(), user, []*repository.BookSource{src}, "fixture", 1, 20, out, nil, nil)
	if len(out.Groups) != 0 || len(out.Failures) != 1 || !errors.Is(out.Failures[0].Err, sandbox.ErrUnsupportedRule) || health.failedID != id || health.code != "unsupported_rule" || fetched != 1 {
		t.Fatalf("explicit invalid rule failure changed: %+v health=%+v", out, health)
	}
	// Legacy searchOne wrapper must also report the same failure.
	trace := &searchSourceTrace{}
	_, err := svc.searchOne(context.WithValue(t.Context(), searchSourceTraceKey{}, trace), src, "fixture", 1, 20)
	if !errors.Is(err, sandbox.ErrUnsupportedRule) || health.code != "unsupported_rule" || trace.RequestRuleUS < 0 {
		t.Fatalf("wrapper error=%v trace=%+v", err, trace)
	}
	t.Log("prepared rules survive synthetic raw replacement; explicit missing rules retain unsupported_rule + health attribution + diagnostic timing")
}
