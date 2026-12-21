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

type opt13FillTrace struct {
	mu      sync.Mutex
	entries []string
}

func (a *opt13FillTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, strings.Join(strings.Fields(strings.ToLower(d.SQL)), " "))
	return ctx
}
func (*opt13FillTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (a *opt13FillTrace) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	q := a.entries
	a.entries = nil
	return q
}
func TestOPT13DeferredOffsetUsesVersionedWriteWithoutProbe(t *testing.T) {
	const origin = "https://opt13-reader-offset.fixture.invalid"
	mock := newTOCMock(map[string]string{origin + "/c1": "<p>" + strings.Repeat("山", 500) + "</p>"})
	trace := &opt13FillTrace{}
	ts, db := newTestServerWithPool(t, mock, func(pool *pgxpool.Pool, deps *api.Deps) {
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = trace
		instrumented, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(instrumented.Close)
		deps.Content = service.NewContentService(instrumented, mock, nil, testCache(), nil, deps.Log)
	})
	base := ts.URL + "/api/v1"
	uid, user, pass := seedUser(t, db)
	tok := login(t, base, user, pass)
	src := seedSource(t, db, uid, origin, msRules)
	st, b := createBook(t, base, tok, "Offline offset witness", src, origin+"/book")
	if st != http.StatusCreated {
		t.Fatal(st)
	}
	insertChapters(t, db, b.ID, src, 2, origin+"/c%d")
	execWave14(t, db, "UPDATE books SET total_chapters=2 WHERE id=$1", b.ID)
	path := base + "/books/" + b.ID.String() + "/progress"
	read := func(t *testing.T) api.Progress {
		t.Helper()
		st, raw := doJSON(t, http.MethodGet, path, tok, nil)
		if st != 200 {
			t.Fatalf("progress HTTP=%d %s", st, raw)
		}
		return decodeWave14[api.Progress](t, raw)
	}
	chapter := func(t *testing.T) {
		t.Helper()
		st, v := getContent(t, base, tok, b.ID.String(), "?chapter_index=0")
		if st != 200 || v.WordCount != 500 {
			t.Fatalf("content HTTP=%d word_count=%d", st, v.WordCount)
		}
	}
	t.Run("unread_does_not_write", func(t *testing.T) {
		trace.take()
		chapter(t)
		sql := strings.Join(trace.take(), "\n")
		if strings.Contains(sql, "update reading_progress") || read(t).Version != 1 {
			t.Fatalf("unsaved progress mutated: %s", sql)
		}
	})
	t.Run("pending_offset_cas_without_extra_query", func(t *testing.T) {
		st, raw := doJSONH(t, http.MethodPut, path, tok, []byte(`{"chapter_index":0,"char_offset":0,"chapter_ratio":0.25,"client_updated_at":"2026-12-01T12:01:00Z","device_id":"reader"}`), map[string]string{"If-Match": "\"1\""})
		if st != 200 {
			t.Fatalf("save HTTP=%d %s", st, raw)
		}
		before := read(t)
		if before.Version != 2 || before.CharOffset != 0 || before.ChapterRatio != 0.25 {
			t.Fatalf("bad precondition: %+v", before)
		}
		trace.take()
		chapter(t)
		statements := trace.take()
		after := read(t)
		if after.CharOffset != 125 || after.Version != before.Version+1 || after.ChapterRatio != before.ChapterRatio ||
			!equalProgressNumber(after.ProgressPercent, before.ProgressPercent) ||
			after.DeviceId == nil || *after.DeviceId != "reader" {
			t.Fatalf("changed saved progress contract: %+v", after)
		}
		updates, probe := 0, 0
		for _, sql := range statements {
			if strings.HasPrefix(sql, "update reading_progress set char_offset=") && strings.Contains(sql, "version=$4") {
				updates++
			}
			if strings.HasPrefix(sql, "select exists(select 1 from reading_progress") {
				probe++
			}
		}
		if updates != 1 {
			t.Fatalf("expected exactly one versioned update: %q", statements)
		}
		if probe != 0 {
			t.Fatalf("OPT13_OFFSET_DUPLICATE_QUERY: observed %d extra existence lookup(s), %d total queries", probe, len(statements))
		}
		t.Logf("versioned update with no existence lookup, %d total queries", len(statements))
	})
	t.Run("completed_offset_is_not_rewritten", func(t *testing.T) {
		old := read(t)
		trace.take()
		chapter(t)
		sql := strings.Join(trace.take(), "\n")
		if read(t).Version != old.Version || strings.Contains(sql, "update reading_progress") {
			t.Fatalf("filled progress rewritten: %s", sql)
		}
	})
}
