//go:build integration

package api_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

type opt13CacheReadabilityTrace struct {
	mu     sync.Mutex
	checks []string
}

func (a *opt13CacheReadabilityTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	sql := strings.ToLower(strings.Join(strings.Fields(d.SQL), " "))
	if strings.Contains(sql, "from chapters") && strings.Contains(sql, "chapter_index is not null") {
		a.mu.Lock()
		a.checks = append(a.checks, sql)
		a.mu.Unlock()
	}
	return ctx
}
func (*opt13CacheReadabilityTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (a *opt13CacheReadabilityTrace) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.checks
	a.checks = nil
	return v
}

func TestOPT13CacheEnqueueOnlyChecksForAnyReadableChapter(t *testing.T) {
	trace := &opt13CacheReadabilityTrace{}
	ts, db := newTestServerWithPool(t, &msFetcher{}, func(pool *pgxpool.Pool, d *api.Deps) {
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = trace
		p, e := pgxpool.NewWithConfig(t.Context(), cfg)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(p.Close)
		d.Jobs = service.NewJobService(p, d.Content, nil, d.Log)
	})
	uid, user, pass := seedUser(t, db)
	base := ts.URL + "/api/v1"
	tok := login(t, base, user, pass)
	mb := seedMultiSourceBook(t, db, base, tok, uid, "测试大目录的预热入口", 128, 0)
	if _, err := db.Exec(t.Context(), `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash,is_volume) VALUES($1,$2,NULL,0,'第一卷','','http://mock-ms2.example/volume','volume-synthetic',true)`, mb.BookID, mb.OtherSource); err != nil {
		t.Fatal(err)
	}
	t.Run("active_source_checks_existence_without_counting", func(t *testing.T) {
		trace.take()
		status, body := cacheJob(t, base, tok, mb.BookID, map[string]any{})
		if status != http.StatusAccepted {
			t.Fatalf("active source refused: %d %s", status, body)
		}
		checks := trace.take()
		if len(checks) != 1 || !strings.Contains(checks[0], "select exists") || strings.Contains(checks[0], "count(") {
			t.Fatalf("OPT13_CACHE_EXISTENCE: actual SQL %q", checks)
		}
	})
	t.Run("volume_only_other_source_still_rejected", func(t *testing.T) {
		status, body := cacheJob(t, base, tok, mb.BookID, map[string]any{"source_id": mb.OtherSource})
		if status != http.StatusUnprocessableEntity || !strings.Contains(string(body), "relocation_failed") {
			t.Fatalf("volume-only target accepted: %d %s", status, body)
		}
	})
	t.Run("queued_duplicate_still_rejected", func(t *testing.T) {
		status, body := cacheJob(t, base, tok, mb.BookID, map[string]any{"source_id": mb.ActiveSource})
		if status != http.StatusConflict {
			t.Fatalf("duplicate changed: %d %s", status, body)
		}
	})
}
