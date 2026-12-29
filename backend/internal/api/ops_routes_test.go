package api_test

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

func TestMetricsAndPprofRestrictedToOpsHandler(t *testing.T) {
	t.Setenv("PPROF_ENABLED", "true")
	cfg, err := pgxpool.ParseConfig("host=" + t.TempDir() + " user=postgres dbname=fixture sslmode=disable connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	sessions, err := service.NewBrowserSessions(pool, service.DefaultBrowserPersistenceDays)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := api.NewBrowserAuth(sessions, "https://fixture.invalid")
	if err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(api.Deps{})

	pubHandler := srv.BrowserHandler(auth)
	for _, p := range []string{"/metrics", "/debug/pprof/"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Host = "fixture.invalid"
		req.TLS = &tls.ConnectionState{}
		pubHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("public %s status = %d, want 404", p, rec.Code)
		}
	}

	opsHandler := srv.OpsHandler()
	for _, p := range []string{"/metrics", "/debug/pprof/"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, p, nil)
		opsHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ops %s status = %d, want 200", p, rec.Code)
		}
	}
}
