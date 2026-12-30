//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

type sourceAdmissionProbe struct {
	source            string
	calls, domainOnly int
}

func (p *sourceAdmissionProbe) Take(context.Context, string, time.Duration) (time.Duration, error) {
	p.domainOnly++
	return 0, errors.New("test stop")
}
func (p *sourceAdmissionProbe) TakeSource(_ context.Context, _ string, source, _ string, n int, window, _ time.Duration) (time.Duration, error) {
	if n == 1 && window == 500*time.Millisecond {
		p.source = source
	}
	p.calls++
	return 0, errors.New("test stop")
}
func (*sourceAdmissionProbe) ReleaseSource(context.Context, string, string) error { return nil }

func TestSourceAdmissionAllServiceEntrypoints(t *testing.T) {
	var identity string
	// One source identity must be shared across independently constructed services.
	f := relocationSeed(t, 2)
	ctx := context.Background()
	_, err := f.pool.Exec(ctx, `UPDATE book_sources SET concurrent_rate='500',rules='{"search":{"searchUrl":"https://example.com/search","bookList":"a"},"toc":{"chapterList":"a","chapterName":"text","chapterUrl":"href"},"content":{"content":"body@text"}}' WHERE id=$1`, f.a)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"search", "toc", "content", "worker", "debug"} {
		t.Run(entry, func(t *testing.T) {
			probe := &sourceAdmissionProbe{}
			ft := fetcher.New(fetcher.Config{DomainLimiter: fetcher.NewDomainLimiter(probe)})
			cs := NewContentService(f.pool, ft, nil, cache.NewMemory(), nil, nil)
			var got error
			switch entry {
			case "search":
				out, e := NewSearchService(f.pool, ft, nil).Search(ctx, f.user, "test", []uuid.UUID{f.a}, 1, 20)
				if e != nil {
					t.Fatal(e)
				}
				if len(out.Failures) != 1 {
					t.Fatal("expected isolated source failure", out)
				}
				got = out.Failures[0].Err
			case "toc":
				_, got = NewTOCService(f.pool, ft, nil).GetChapters(ctx, f.user, f.book, nil, true)
			case "content":
				idx := 0
				_, got = cs.Get(ctx, f.user, f.book, &idx, nil)
			case "worker":
				src, e := repository.NewSourceRepository().Get(ctx, f.pool, f.user, f.a)
				if e != nil {
					t.Fatal(e)
				}
				ch, e := repository.NewChapterRepository().GetByIndex(ctx, f.pool, f.user, f.book, f.a, 0)
				if e != nil {
					t.Fatal(e)
				}
				got = cs.WarmChapterForSource(ctx, f.user, f.book, src, ch)
			case "debug":
				_, _, got = NewDebugService(f.pool, ft, nil).Debug(ctx, f.user, f.a, "content", "body@text", nil, nil, 1024)
			}
			if !errors.Is(got, fetcher.ErrRateLimit) || probe.calls != 1 || probe.domainOnly != 0 || probe.source == "" {
				t.Fatal("source policy not propagated", probe, got)
			}
			if identity == "" {
				identity = probe.source
			} else if identity != probe.source {
				t.Fatal("services use different source identities")
			}
		})
	}
}

type queuedAjax struct{ entered chan struct{} }

func (c queuedAjax) Do(ctx context.Context, _, _ string, _ []byte) ([]byte, error) {
	close(c.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSourceAdmissionSandboxQueueHealth(t *testing.T) {
	ctx := t.Context()
	client := queuedAjax{entered: make(chan struct{})}
	sb := sandbox.New(sandbox.Config{MaxConcurrent: 1, QueueTimeout: 20 * time.Millisecond}, client)
	ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(`<li><a href="/a">A</a></li>`)}, nil
	})
	const rules = `{
		"search":{"searchUrl":"https://example.com/search","bookList":"li","name":"@js:'A'","bookUrl":"a@href"},
		"toc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href","isVolume":"@js:false"},
		"content":{"content":"@js:'body'"}
	}`
	f, wp, js := batch2JobFixture(t, rules, ft, sb)
	execConsistencySQL(t, f.pool, "UPDATE book_sources SET failure_count=3 WHERE id=$1", f.b)
	held, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); _, _ = sb.Eval(held, `java.ajax("https://example.com/slow")`, nil) }()
	defer func() { cancel(); <-done }()
	select {
	case <-client.entered:
	case <-time.After(time.Second):
		t.Fatal("slow rule did not acquire slot")
	}

	out, err := NewSearchService(f.pool, ft, sb).Search(ctx, f.user, "A", []uuid.UUID{f.b}, 1, 20)
	if err != nil || len(out.Failures) != 1 || !errors.Is(out.Failures[0].Err, sandbox.ErrSandboxQueueTimeout) {
		t.Fatal("queue lost in search", out, err)
	}
	raw, _ := json.Marshal(map[string]uuid.UUID{"book_id": f.book, "source_id": f.b})
	toc, err := js.jobs.Create(ctx, f.pool, f.user, "toc_refresh", raw)
	if err != nil || !wp.executeNext(ctx) {
		t.Fatal("TOC claim", err)
	}
	batch2Final(t, f, js, toc.ID, "service_unavailable")
	index := 0
	job, err := js.CacheBook(ctx, f.user, f.book, CacheBookInput{SourceID: &f.b, FromChapter: &index, ToChapter: &index})
	if err != nil || !wp.executeNext(ctx) {
		t.Fatal("cache claim", err)
	}
	batch2Final(t, f, js, job.ID, "service_unavailable")
	var count, failures int
	err = f.pool.QueryRow(ctx, `SELECT failure_count,(SELECT count(*) FROM source_failures WHERE source_id=$1)
		FROM book_sources WHERE id=$1 AND user_id=$2`, f.b, f.user).Scan(&count, &failures)
	if err != nil || count != 3 || failures != 0 {
		t.Fatalf("queue changed source health: count=%d failures=%d err=%v", count, failures, err)
	}
}
