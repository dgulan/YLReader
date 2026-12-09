package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

func TestWave07TOCComplexPagination(t *testing.T) {
	const start = "https://fixture.invalid/toc"
	const second = "https://fixture.invalid/toc/2"
	for _, kind := range []string{"normal", "duplicate", "upstream"} {
		t.Run(kind, func(t *testing.T) {
			var visited []string
			ft := &tocCompleteFetcher{page: func(_ context.Context, target string) (*fetcher.Response, error) {
				visited = append(visited, target)
				var body string
				switch target {
				case start:
					body = `<ul class="a"><li><a href="/one">Same</a></li><li><a href="/three">Same</a></li></ul><ul class="b"><li><a href="/two">Second</a></li></ul><a rel="next" href="/toc/2?noise=1">next</a>`
				case second:
					if kind == "upstream" {
						return nil, fetcher.ErrUpstreamError
					}
					body = `<ul class="a"><li><a href="/four">Fourth</a></li></ul>`
					if kind == "duplicate" {
						body += `<a rel="next" href="/toc?noise=2">cycle</a>`
					}
				default:
					return nil, fmt.Errorf("unexpected fixture URL %q", target)
				}
				return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(body)}, nil
			}}
			service := &TOCService{ft: ft, sb: sandbox.New(sandbox.Config{}, nil), sleep: func(context.Context, time.Duration) error { return nil }}
			rules := tocRules{
				ChapterList: ".a li%%.b li", ChapterName: `@put:{u:a@href}a@text`, ChapterUrl: `@get:{u}`,
				NextTocURL: `a.next@href||a[rel=next]@href##\?.*##<js>result</js>`,
			}
			got, err := service.fetchTOC(t.Context(), rules, start)
			if !slices.Equal(visited, []string{start, second}) {
				t.Errorf("pages=%q error=%v", visited, err)
			}
			if kind != "normal" {
				wantErr := sandbox.ErrRuleExecution
				if kind == "upstream" {
					wantErr = fetcher.ErrUpstreamError
				}
				if len(got) != 0 || !errors.Is(err, wantErr) {
					t.Errorf("published=%d error=%v want=%v", len(got), err, wantErr)
				}
				return
			}
			if err != nil || len(got) != 4 {
				t.Fatalf("chapters=%v err=%v", got, err)
			}
			for i, path := range []string{"/one", "/two", "/three", "/four"} {
				ch := got[i]
				if ch.URL != "https://fixture.invalid"+path || ch.ChapterIndex == nil || *ch.ChapterIndex != int32(i) {
					t.Errorf("chapter %d: URL=%q index=%v", i, ch.URL, ch.ChapterIndex)
				}
			}
			t.Logf("visited %v; chapters one, two, three, four; equal titles kept distinct", visited)
		})
	}
}

func TestWave07WordCountFormats(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"1200", 1200}, {" 1200字 ", 1200}, {"1.2万", 12000}, {"12.5万字", 125000},
		{"0.0001万", 1}, {"1.00010万", 10001}, {"0", 0}, {"-12万", 0}, {"0.00001万", 0},
		{"12.字", 0}, {"1.万", 0}, {".1万", 0}, {"约12万字", 0}, {"10-12万", 0},
		{"999999999999999999999万", 0}, {"999999999999999999999", 0}, {"", 0},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got := parseSearchWordCount(tc.value)
			if tc.want == 0 {
				if got != nil {
					t.Errorf("invalid input produced %d", *got)
				}
			} else if got == nil || *got != tc.want {
				t.Errorf("value=%q count=%v want=%d", tc.value, got, tc.want)
			}
		})
	}
	t.Run("json_list", func(t *testing.T) {
		s := NewSearchService(nil, nil, nil)
		got, err := s.parseBookList(t.Context(), `{"items":[{"name":"A","url":"/a","count":1200},{"name":"B","url":"/b","count":"12.5万字"},{"name":"C","url":"/c"}]}`,
			"https://fixture.invalid", searchRules{BookList: "$.items[*]", Name: "name", BookURL: "url", WordCount: "count"})
		if err != nil || len(got) != 3 || got[0].WordCount == nil || *got[0].WordCount != 1200 || got[1].WordCount == nil || *got[1].WordCount != 125000 || got[2].WordCount != nil {
			t.Fatalf("items=%+v err=%v", got, err)
		}
	})
	t.Run("detail_fallback", func(t *testing.T) {
		ft := &wave06SearchFetcher{body: "<h1>Book</h1><small>1200字</small>", finalURL: "https://fixture.invalid/book/1"}
		src := &repository.BookSource{BookSourceURL: "https://fixture.invalid", Rules: json.RawMessage(`{"searchUrl":"/search","ruleSearch":{"bookList":"article"},"ruleBookInfo":{"name":"h1@text","wordCount":"small@text"}}`)}
		got, err := NewSearchService(nil, ft, nil).searchOne(t.Context(), src, "Book", 1, 20)
		if err != nil || len(got) != 1 || got[0].WordCount == nil || *got[0].WordCount != 1200 {
			t.Fatalf("items=%+v err=%v", got, err)
		}
	})
}

type wave07CancelContext struct {
	context.Context
	canceledChecks int
}

func (ctx *wave07CancelContext) Err() error {
	err := ctx.Context.Err()
	if err != nil {
		ctx.canceledChecks++
	}
	return err
}

func TestWave07ParseCancellation(t *testing.T) {
	const body = `<article><a href="/first">First</a></article><article><a href="/second">Second</a></article><article><a href="/third">Third</a></article>`
	const name = `@js: "book"`
	t.Run("parser_stops_before_next_node", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx := &wave07CancelContext{Context: parent}
			evaluations := 0
			sb := sandbox.New(sandbox.Config{OnEvaluation: func(err error) {
				if err == nil {
					evaluations++
					time.Sleep(time.Millisecond)
					cancel()
				}
			}}, nil)
			svc := NewSearchService(nil, nil, sb)
			got, err := svc.parseBookList(ctx, body, "https://fixture.invalid", searchRules{BookList: "article", Name: name, BookURL: "a@href"})
			if !errors.Is(err, context.Canceled) || len(got) != 0 || evaluations != 1 || ctx.canceledChecks != 1 {
				t.Fatalf("items=%d err=%v evaluations=%d canceled checks=%d (one boundary check expected)", len(got), err, evaluations, ctx.canceledChecks)
			}
			t.Log("first field finished; cancellation stopped the next node at its boundary")
		})
	})
	t.Run("source_outcome_and_slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			shouldCancel := true
			sb := sandbox.New(sandbox.Config{OnEvaluation: func(err error) {
				if err == nil && shouldCancel {
					time.Sleep(time.Millisecond)
					cancel()
				}
			}}, nil)
			f := &wave06SearchFetcher{body: body}
			health := &stubHealthStore{}
			svc := NewSearchService(nil, f, sb).WithHealth(NewSourceHealthServiceWithStore(health, nil))
			src := &repository.BookSource{ID: uuid.New(), UserID: uuid.New(), BookSourceURL: "https://fixture.invalid",
				Rules: json.RawMessage(`{"searchUrl":"/s","ruleSearch":{"bookList":"article","name":"@js: 'book'","bookUrl":"a@href"}}`)}
			out := &SearchOutcome{}
			svc.searchSources(ctx, src.UserID, []*repository.BookSource{src}, "book", 1, 20, out, nil, nil)
			if len(out.Groups) != 0 || len(out.Failures) != 1 || !errors.Is(out.Failures[0].Err, context.Canceled) || health.failureCalls != 0 || health.successCalls != 0 {
				t.Fatalf("outcome=%+v health=%+v", out, health)
			}
			assertSearchAdmissionIdle(t, svc)
			shouldCancel = false
			out = &SearchOutcome{}
			svc.searchSources(t.Context(), src.UserID, []*repository.BookSource{src}, "book", 1, 20, out, nil, nil)
			if len(out.Groups) != 1 || len(out.Groups[0].Items) != 3 || len(out.Failures) != 0 || health.successCalls != 1 {
				t.Fatalf("normal search failed: outcome=%+v health=%+v", out, health)
			}
			assertSearchAdmissionIdle(t, svc)
		})
	})
}
