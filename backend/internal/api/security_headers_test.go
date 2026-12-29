package api

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/service"
)

func TestSecurityHeadersOnErrorsAndHealth(t *testing.T) {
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
	auth, err := NewBrowserAuth(sessions, "https://fixture.invalid")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewServer(Deps{}).BrowserHandler(auth)
	for _, path := range []string{"/healthz", "/api/v1/books", "/not-a-route"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "fixture.invalid"
		req.TLS = &tls.ConnectionState{}
		handler.ServeHTTP(w, req)
		for key, value := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer"} {
			if w.Header().Get(key) != value {
				t.Fatalf("%s missing %s", path, key)
			}
		}
	}
}
