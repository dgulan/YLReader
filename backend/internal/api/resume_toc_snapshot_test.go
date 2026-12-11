//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/service"
)

type resumeTOCTraceKey struct{}
type resumeTOCTrace struct {
	armed   atomic.Bool
	ready   chan struct{}
	release chan struct{}
}

func (t *resumeTOCTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "AS is_overridden") && t.armed.CompareAndSwap(true, false) {
		return context.WithValue(ctx, resumeTOCTraceKey{}, true)
	}
	return ctx
}
func (t *resumeTOCTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if ctx.Value(resumeTOCTraceKey{}) != true || d.Err != nil {
		return
	}
	t.ready <- struct{}{}
	select {
	case <-t.release:
	case <-ctx.Done():
	}
}
func TestResumeTOCTotalFromReturnedSnapshot(t *testing.T) {
	trace := &resumeTOCTrace{ready: make(chan struct{}, 1), release: make(chan struct{})}
	ft := mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Error("cached catalog must not fetch")
		return nil, fmt.Errorf("unexpected fetch")
	}}
	ts, pool := newTestServerWithPool(t, ft, func(pool *pgxpool.Pool, deps *api.Deps) {
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = trace
		traced, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		deps.TOC = service.NewTOCService(traced, ft, sandbox.New(sandbox.Config{}, nil))
	})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	src := seedSource(t, pool, uid, "https://toc-snapshot.example", "{}")
	code, book := createBook(t, base, token, "目录总数", src, "https://toc-snapshot.example/novel")
	if code != http.StatusCreated {
		t.Fatalf("book create=%d", code)
	}
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume)
      VALUES ($1,$2,NULL,0,'卷上','卷上','https://toc-snapshot.example/volume','vol',true),
             ($1,$2,0,1,'第一章','n:1','https://toc-snapshot.example/one','one',false),
             ($1,$2,1,2,'第二章','n:2','https://toc-snapshot.example/two','two',false)`, book.ID, src); err != nil {
		t.Fatal(err)
	}
	endpoint := base + "/books/" + book.ID.String() + "/chapters"
	check := func(t *testing.T, r wave16Response) {
		t.Helper()
		if r.err != nil || r.status != http.StatusOK {
			t.Fatalf("TOC=%d error=%v %s", r.status, r.err, r.body)
		}
		var v api.ChapterList
		if err := json.Unmarshal(r.body, &v); err != nil {
			t.Fatal(err)
		}
		if len(v.Items) != 3 || !v.Items[0].IsVolume || v.Items[0].ChapterIndex != nil || v.Items[2].Title != "第二章" {
			t.Fatalf("mixed list invalid: %s", r.body)
		}
		if v.Total != 2 {
			t.Errorf("TOC total came from a later snapshot: total=%d want 2 from returned rows", v.Total)
		}
	}
	t.Run("stable-with-volume", func(t *testing.T) { check(t, wave16HTTP(t.Context(), http.MethodGet, endpoint, token, nil)) })
	t.Run("concurrent-list-and-count", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		defer close(trace.release)
		trace.armed.Store(true)
		result := make(chan wave16Response, 1)
		go func() { result <- wave16HTTP(ctx, http.MethodGet, endpoint, token, nil) }()
		select {
		case <-trace.ready:
		case r := <-result:
			t.Fatalf("list did not reach phase control: %+v", r)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if _, err := pool.Exec(ctx, "DELETE FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index=1", book.ID, src); err != nil {
			t.Fatal(err)
		}
		var remaining int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index IS NOT NULL", book.ID, src).Scan(&remaining); err != nil || remaining != 1 {
			t.Fatalf("independent post-commit readable count=%d, err=%v", remaining, err)
		}
		t.Logf("independent post-commit readable count=%d", remaining)
		trace.release <- struct{}{}
		select {
		case r := <-result:
			check(t, r)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	})
}
