//go:build integration

package api_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/service"
)

type resumeSettingsCommitKey struct{}
type resumeSettingsCommitPause struct {
	arm    atomic.Bool
	signal chan uint32
	resume chan struct{}
}

func (pause *resumeSettingsCommitPause) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.EqualFold(strings.TrimSpace(d.SQL), "commit") && pause.arm.CompareAndSwap(true, false) {
		return context.WithValue(ctx, resumeSettingsCommitKey{}, true)
	}
	return ctx
}
func (pause *resumeSettingsCommitPause) TraceQueryEnd(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryEndData) {
	if ctx.Value(resumeSettingsCommitKey{}) != true || d.Err != nil || d.CommandTag.String() != "COMMIT" {
		return
	}
	pause.signal <- c.PgConn().PID()
	select {
	case <-pause.resume:
	case <-ctx.Done():
	}
}

func TestResumeSettingsPatchOwnWrite(t *testing.T) {
	pause := &resumeSettingsCommitPause{signal: make(chan uint32, 1), resume: make(chan struct{})}
	ts, pool := newTestServerWithPool(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("ordinary setting should not fetch")
		return nil, nil
	}}, func(pool *pgxpool.Pool, deps *api.Deps) {
		config := pool.Config()
		config.ConnConfig.Tracer = pause
		traced, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		deps.Settings = service.NewSettingsService(traced, deps.Log)
	})
	base := ts.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	endpoint := base + "/settings"
	t.Run("normal-patch", func(t *testing.T) {
		status, raw := doJSON(t, http.MethodPatch, endpoint, token, []byte(`{"reader.keep":"font","reader.theme":"warm"}`))
		if status != http.StatusOK || !strings.Contains(string(raw), `"reader.keep":"font"`) {
			t.Fatalf("normal PATCH=%d: %s", status, raw)
		}
	})
	t.Run("own-committed-write", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		defer close(pause.resume)
		pause.arm.Store(true)
		results := make(chan wave16Response, 1)
		go func() {
			results <- wave16HTTP(ctx, http.MethodPatch, endpoint, token, []byte(`{"reader.theme":"light"}`))
		}()
		var aPID uint32
		select {
		case aPID = <-pause.signal:
		case r := <-results:
			t.Fatalf("request returned before commit control: %+v", r)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		var prior string
		var readerPID uint32
		if err := pool.QueryRow(ctx, "SELECT value #>> '{}',pg_backend_pid() FROM app_settings WHERE user_id=$1 AND key='reader.theme'", user).Scan(&prior, &readerPID); err != nil || prior != "light" || readerPID == aPID {
			t.Fatalf("first commit did not independently persist: %q, %d/%d, %v", prior, readerPID, aPID, err)
		}
		status, raw := doJSON(t, http.MethodPatch, endpoint, token, []byte(`{"reader.theme":"dark"}`))
		if status != http.StatusOK || !strings.Contains(string(raw), `"reader.theme":"dark"`) {
			t.Fatalf("second PATCH=%d: %s", status, raw)
		}
		pause.resume <- struct{}{}
		var first wave16Response
		select {
		case first = <-results:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if first.err != nil || first.status != http.StatusOK {
			t.Fatalf("first PATCH %d %v", first.status, first.err)
		}
		var current string
		if err := pool.QueryRow(ctx, "SELECT value #>> '{}' FROM app_settings WHERE user_id=$1 AND key='reader.theme'", user).Scan(&current); err != nil || current != "dark" {
			t.Fatalf("second commit did not persist: %v %q", err, current)
		}
		t.Logf("independent backend %d observed committed light then dark; first backend %d", readerPID, aPID)
		if !strings.Contains(string(first.body), `"reader.theme":"light"`) || !strings.Contains(string(first.body), `"reader.keep":"font"`) {
			t.Errorf("first PATCH returned somebody else's later settings: %s", first.body)
		}
	})
}
