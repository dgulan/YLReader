//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func TestFixAuditP1_4UncertainCommit(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedUserForServiceTest(t, p)
	st := &countingStorage{}
	s := NewImportService(p, st, nil)
	s.handleCommitError(t.Context(), u, uuid.New(), errors.New("synthetic network EOF during commit"))
	if st.calls() != 0 {
		t.Fatal("uncertain commit deleted storage")
	}
	s.handleCommitError(t.Context(), u, uuid.New(), pgx.ErrTxCommitRollback)
	if st.calls() != 1 {
		t.Fatal("definite rollback not cleaned")
	}
}
func TestFixAuditP1_5OverrideIdentity(t *testing.T) {
	f := relocationSeed(t, 3)
	mem := cache.NewMemory()
	calls := 0
	ft := wave08Fetcher(func(c context.Context, u string) (*fetcher.Response, error) {
		calls++
		_, e := f.pool.Exec(c, `UPDATE chapters SET url='https://example.com/replaced',url_hash='new' WHERE book_id=$1 AND source_id=$2 AND chapter_index=0`, f.book, f.a)
		if e != nil {
			return nil, e
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<body>synthetic chapter</body>")}, nil
	})
	_, _, _, e := NewOverrideService(f.pool).WithContent(NewContentService(f.pool, ft, nil, mem, nil, nil)).SetWithPreview(t.Context(), f.user, f.book, 0, "https://example.com/override", &f.a)
	var n int
	if q := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM chapter_source_overrides WHERE book_id=$1", f.book).Scan(&n); q != nil {
		t.Fatal(q)
	}
	_, ce := mem.Get(t.Context(), fmt.Sprintf("%s:%s:%s:0", contentCachePrefix, f.book, f.a))
	if !errors.Is(e, ErrRelocationFailed) || n != 0 || calls != 1 || !errors.Is(ce, cache.ErrMiss) {
		t.Fatalf("stale chapter override accepted: %v rows=%d calls=%d cache=%v", e, n, calls, ce)
	}
}
func TestFixAuditP2_9WrongMapping(t *testing.T) {
	f := relocationSeed(t, 3)
	s := NewMappingService(f.pool)
	target := "https://example.com/new"
	for _, dry := range []bool{true, false} {
		_, e := s.Switch(t.Context(), f.user, f.book, f.b, &target, dry)
		if !errors.Is(e, ErrRelocationFailed) {
			t.Errorf("dry=%v reused old catalogue: %v", dry, e)
		}
	}
	known := "https://example.com/target"
	if r, e := s.Switch(t.Context(), f.user, f.book, f.b, &known, true); e != nil || r == nil {
		t.Fatalf("exact cached mapping rejected: %v", e)
	}
	execConsistencySQL(t, f.pool, "INSERT INTO book_source_mappings(book_id,source_id,book_url,sync_status) VALUES($1,$2,$3,'pending')", f.book, f.b, target)
	if _, e := s.Switch(t.Context(), f.user, f.book, f.b, &known, true); !errors.Is(e, ErrRelocationFailed) {
		t.Fatalf("ambiguous catalogue accepted: %v", e)
	}
}
func TestFixAuditP2_10LatestSource(t *testing.T) {
	var f relocationFixture
	calls := 0
	ft := wave08Fetcher(func(c context.Context, u string) (*fetcher.Response, error) {
		calls++
		if calls == 1 {
			_, e := f.pool.Exec(c, `UPDATE book_sources SET rules='{"ruleContent":{"content":"#new@text"}}' WHERE id=$1`, f.b)
			if e != nil {
				return nil, e
			}
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<p id='old'>old</p><p id='new'>new</p>")}, nil
	})
	f, wp, js := batch2JobFixture(t, `{"ruleContent":{"content":"#old@text"}}`, ft, nil)
	j, e := js.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b})
	if e != nil {
		t.Fatal(e)
	}
	if !wp.executeNext(t.Context()) {
		t.Fatal("no claim")
	}
	got, e := js.jobs.GetByID(t.Context(), f.pool, f.user, j.ID)
	if e != nil || got.Status != "succeeded" {
		t.Fatalf("job %+v %v", got, e)
	}
	for i := 1; i < 3; i++ {
		raw, e := js.content.cache.Get(t.Context(), fmt.Sprintf("%s:%s:%s:%d", contentCachePrefix, f.book, f.b, i))
		if e != nil || !strings.Contains(string(raw), `"content":"new"`) {
			t.Errorf("chapter %d stale cache %s %v", i, raw, e)
		}
	}
}
func TestFixAuditP2_11CacheBook(t *testing.T) {
	f := relocationSeed(t, 3)
	s := NewJobService(f.pool, NewContentService(f.pool, wave08Fetcher(nil), nil, nil, nil, nil), nil, nil)
	j, e := s.CacheBook(t.Context(), f.user, f.book, CacheBookInput{SourceID: &f.b})
	if j != nil || !errors.Is(e, ErrUnprocessable) {
		t.Fatalf("nil cache accepted: %+v %v", j, e)
	}
}

type auditHealth struct{ failures int }

func (h *auditHealth) RecordSuccess(context.Context, uuid.UUID, uuid.UUID, int32) error { return nil }
func (h *auditHealth) RecordFailure(context.Context, uuid.UUID, uuid.UUID, string, string, string, time.Duration) error {
	h.failures++
	return nil
}
func TestFixAuditP2_13LocalNextHealth(t *testing.T) {
	f := relocationSeed(t, 3)
	execConsistencySQL(t, f.pool, `UPDATE book_sources SET rules='{"ruleContent":{"content":"p@text","nextContentUrl":"a.next@href"}}' WHERE id=$1`, f.a)
	ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte("<p>body</p><a class='next' href='/0-2'>next</a>")}, nil
	})
	h := &auditHealth{}
	s := NewContentService(f.pool, ft, nil, cache.NewMemory(), nil, nil).WithHealth(NewSourceHealthServiceWithStore(h, nil))
	s.pool = batch5FaultPool{f.pool, "SELECT COALESCE((", errors.New("synthetic DB fault")}
	b, e := repository.NewBookRepository().Get(t.Context(), f.pool, f.user, f.book)
	if e != nil {
		t.Fatal(e)
	}
	i := 0
	if _, e = s.get(t.Context(), f.user, f.book, &i, nil, b, true); e == nil {
		t.Fatal("DB fault disappeared")
	}
	src, e := repository.NewSourceRepository().Get(t.Context(), f.pool, f.user, f.a)
	if e != nil {
		t.Fatal(e)
	}
	ch, e := repository.NewChapterRepository().GetByIndex(t.Context(), f.pool, f.user, f.book, f.a, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.WarmChapterForSource(t.Context(), f.user, f.book, src, ch); e == nil {
		t.Fatal("DB fault disappeared")
	}
	if h.failures != 0 {
		t.Fatalf("local DB error penalized source %d", h.failures)
	}
}
func TestFixAuditP2_15DebugBase(t *testing.T) {
	f := relocationSeed(t, 3)
	target := "https://fixture.invalid/request"
	final := "https://fixture.invalid/final/page"
	ft := wave08Fetcher(func(context.Context, string) (*fetcher.Response, error) {
		return &fetcher.Response{StatusCode: 200, FinalURL: final, Body: []byte("<p>body</p>")}, nil
	})
	s := NewDebugService(f.pool, ft, sandbox.New(sandbox.Config{}, nil))
	for _, tc := range []struct {
		raw  *string
		v    map[string]any
		want string
	}{{&target, nil, final}, {&target, map[string]any{"html": "<p>x</p>"}, target}, {&target, map[string]any{"html": "<p>x</p>", "baseUrl": "explicit"}, "explicit"}} {
		got, _, e := s.Debug(t.Context(), f.user, f.a, "string", "@js:baseUrl", tc.raw, tc.v, 1024)
		if e != nil || got != tc.want {
			t.Errorf("base %q want %q err=%v", got, tc.want, e)
		}
	}
}
func TestFixAuditP2_14DebugCharset(t *testing.T) {
	target := os.Getenv("AUDIT_CHARSET_URL")
	if target == "" {
		t.Skip("isolated native fixture required")
	}
	if !strings.HasPrefix(target, "http://192.0.2.23:8080/") {
		t.Fatal("not isolated fixture")
	}
	f := relocationSeed(t, 3)
	execConsistencySQL(t, f.pool, "UPDATE book_sources SET charset='gbk',book_source_url=$1 WHERE id=$2", target, f.a)
	s := NewDebugService(f.pool, fetcher.New(fetcher.Config{}), nil)
	got, _, e := s.Debug(t.Context(), f.user, f.a, "string", "a[data-label='掳ABC']@text", &target, nil, 1024)
	if e != nil || got != "synthetic" {
		t.Fatalf("GBK debug %q %v", got, e)
	}
}
