package api

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/service"
)

func TestBatch7YLB044AuthErrors(t *testing.T) {
	e, err := NewBrowserEntrance([]string{"https://fixture.invalid"}, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig("host=" + t.TempDir() + " user=postgres dbname=fixture sslmode=disable connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	sessions, err := service.NewBrowserSessions(pool, 30)
	if err != nil {
		t.Fatal(err)
	}
	b := &BrowserAuth{primary: e, sessions: sessions, now: func() time.Time { return time.Unix(2000, 0) }}
	h := b.Handler(http.NotFoundHandler())
	request := func(path, body string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = "fixture.invalid"
		r.TLS = &tls.ConnectionState{}
		r.Header.Set("Origin", "https://fixture.invalid")
		r.Header.Set(browserCSRFHeader, "1")
		if c != nil {
			r.AddCookie(c)
		}
		w := deadlineRecorder{httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		return w.ResponseRecorder
	}
	t.Run("NUL", func(t *testing.T) {
		w := request("/api/v1/auth/login", `{"username":"bad\u0000name","password":"synthetic"}`, nil)
		if w.Code != 401 || !strings.Contains(w.Body.String(), "unauthorized") {
			t.Fatalf("NUL input reached backend: %d", w.Code)
		}
	})
	t.Run("dead cookie", func(t *testing.T) {
		w := request("/api/v1/auth/logout", "", &http.Cookie{Name: browserCookieName, Value: "invalid-fixture-cookie"})
		cookies := w.Result().Cookies()
		if w.Code != 204 || len(cookies) != 1 || cookies[0].Name != browserCookieName || cookies[0].MaxAge >= 0 || !cookies[0].Secure || !cookies[0].HttpOnly || cookies[0].Path != "/" || cookies[0].SameSite != http.SameSiteLaxMode {
			t.Fatalf("dead cookie was not cleared: status=%d cookies=%d", w.Code, len(cookies))
		}
	})
	for _, code := range []string{"session_account_changed", "invalid_current_password", "account_rename_unavailable", "account_conflict", "service_unavailable", "method_not_allowed"} {
		t.Run(code, func(t *testing.T) {
			if messageForCode(code) == "internal error" {
				t.Error("known v2 code returned generic internal error")
			}
		})
	}
}
