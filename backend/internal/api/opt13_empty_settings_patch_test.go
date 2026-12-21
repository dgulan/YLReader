//go:build integration

package api_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

type opt13EmptySettingTrace struct {
	mu         sync.Mutex
	statements []string
}

func (a *opt13EmptySettingTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	a.mu.Lock()
	a.statements = append(a.statements, strings.ToLower(strings.TrimSpace(d.SQL)))
	a.mu.Unlock()
	return ctx
}
func (*opt13EmptySettingTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (a *opt13EmptySettingTrace) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.statements
	a.statements = nil
	return v
}

func TestOPT13EmptySettingsPatchReadsWithoutWriteTransaction(t *testing.T) {
	trace := &opt13EmptySettingTrace{}
	ts, db := newTestServerWithPool(t, nil, func(pool *pgxpool.Pool, deps *api.Deps) {
		cfg := pool.Config()
		cfg.ConnConfig.Tracer = trace
		p, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		deps.Settings = service.NewSettingsService(p, deps.Log)
	})
	_, user, pass := seedUser(t, db)
	base := ts.URL + "/api/v1"
	tok := login(t, base, user, pass)
	endpoint := base + "/settings"
	t.Run("nonempty_patch_control", func(t *testing.T) {
		trace.take()
		status, body := doJSON(t, http.MethodPatch, endpoint, tok, []byte(`{"reader.theme":"paper","reader.scale":1.125}`))
		if status != http.StatusOK || !strings.Contains(string(body), `"reader.theme":"paper"`) {
			t.Fatalf("PATCH status %d: %s", status, body)
		}
		sql := strings.Join(trace.take(), "\n")
		if !strings.Contains(sql, "begin") || !strings.Contains(sql, "insert into app_settings") || !strings.Contains(sql, "commit") {
			t.Fatalf("nonempty patch lost transactional write: %s", sql)
		}
	})
	t.Run("empty_patch_same_snapshot_one_statement", func(t *testing.T) {
		gs, old := doJSON(t, http.MethodGet, endpoint, tok, nil)
		getTrace := trace.take()
		status, now := doJSON(t, http.MethodPatch, endpoint, tok, []byte(`{}`))
		patchTrace := trace.take()
		if gs != http.StatusOK || status != http.StatusOK || string(old) != string(now) {
			t.Fatalf("contract changed: before=%d %s patch=%d %s", gs, old, status, now)
		}
		if len(getTrace) != 1 || !strings.Contains(getTrace[0], "from app_settings") {
			t.Fatalf("normal GET query: %q", getTrace)
		}
		if !reflect.DeepEqual(getTrace, patchTrace) {
			t.Fatalf("OPT13_SETTINGS_EMPTY_SQL: empty patch SQL %q, want GET SQL %q", patchTrace, getTrace)
		}
	})
	t.Run("null_deletes_control", func(t *testing.T) {
		trace.take()
		status, body := doJSON(t, http.MethodPatch, endpoint, tok, []byte(`{"reader.theme":null}`))
		if status != http.StatusOK || strings.Contains(string(body), "reader.theme") || !strings.Contains(string(body), "1.125") {
			t.Fatalf("deletion contract %d %s", status, body)
		}
		if !strings.Contains(strings.Join(trace.take(), "\n"), "delete from app_settings") {
			t.Fatal("nonempty deletion bypassed write")
		}
	})
}
