//go:build integration

package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/service"
)

// In-memory HTTP recorder, not a TCP listener. Auth still requires TLS,
// exact Host, Origin/CSRF and owner/session fences. The PG socket is isolated.
type credentialsRecorder struct{ *httptest.ResponseRecorder }

func (*credentialsRecorder) SetReadDeadline(time.Time) error { return nil }

func TestCredentialsAtomicPostgres(t *testing.T) {
	socket := os.Getenv("YLREADER_AUX_PRIVATE_SOCKET")
	if socket == "" {
		t.Skip("private synthetic PG fixture not configured")
	}
	if filepath.Clean(socket) != socket || !strings.HasPrefix(socket, "/tmp/ylauth.") || !strings.HasSuffix(socket, "/pg") {
		t.Fatal("unexpected test socket")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	connect := func(role string) *pgxpool.Pool {
		c, e := pgxpool.ParseConfig("host=" + socket + " port=5432 dbname=aux_credentials_fixture user=" + role + " sslmode=disable connect_timeout=3")
		if e != nil || c.ConnConfig.Host != socket || c.ConnConfig.Database != "aux_credentials_fixture" || c.ConnConfig.User != role || len(c.ConnConfig.Fallbacks) != 0 {
			t.Fatal("invalid fixture config")
		}
		p, e := pgxpool.NewWithConfig(ctx, c)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(p.Close)
		var db, listen string
		var unix bool
		if e = p.QueryRow(ctx, "SELECT current_database(),current_setting('listen_addresses'),inet_server_addr() IS NULL").Scan(&db, &listen, &unix); e != nil || db != "aux_credentials_fixture" || listen != "" || !unix {
			t.Fatal("not private fixture", e)
		}
		return p
	}
	admin, app := connect("postgres"), connect("ylreader_app")
	exec := func(p *pgxpool.Pool, q string, args ...any) {
		t.Helper()
		if _, e := p.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	const pw = "OldFixtureA9"
	const np = "NewFixtureB8"
	const np2 = "NewFixtureC7"
	h, e := service.HashPassword(pw)
	if e != nil {
		t.Fatal(e)
	}
	var id, other uuid.UUID
	for _, v := range []struct {
		name string
		id   *uuid.UUID
	}{{"aux-alice", &id}, {"aux-other", &other}} {
		if e = app.QueryRow(ctx, "INSERT INTO users(username,password_hash) VALUES($1,$2) RETURNING id", v.name, h).Scan(v.id); e != nil {
			t.Fatal(e)
		}
	}
	svc, e := service.NewBrowserSessions(app, 30)
	if e != nil {
		t.Fatal(e)
	}
	const origin = "https://127.0.0.1:18443"
	auth, e := NewBrowserAuth(svc, origin)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	auth.now = func() time.Time { now = now.Add(6 * time.Second); return now }
	handler := NewServer(Deps{}).BrowserHandler(auth)
	type session struct {
		secret string
		info   service.BrowserSessionInfo
	}
	login := func(name, password string, want uuid.UUID) session {
		t.Helper()
		a, i, s, e := svc.Login(ctx, name, password, false)
		if e != nil || a.ID != want {
			t.Fatal("login failed", e)
		}
		return session{s, i}
	}
	one, two, foreign := login("aux-alice", pw, id), login("aux-alice", pw, id), login("aux-other", pw, other)
	send := func(handler http.Handler, path, body string, s session, owner uuid.UUID, csrf string, want int, code string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/"+path, strings.NewReader(body)).WithContext(ctx)
		req.Host = "127.0.0.1:18443"
		req.TLS = &tls.ConnectionState{}
		req.Header.Set("Origin", origin)
		req.Header.Set(browserCSRFHeader, csrf)
		req.Header.Set(browserAccountHeader, owner.String())
		req.Header.Set(browserDeviceHeader, s.info.ID.String())
		req.AddCookie(&http.Cookie{Name: browserCookieName, Value: s.secret})
		w := &credentialsRecorder{httptest.NewRecorder()}
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s status wanted %d got %d", path, want, w.Code)
		}
		if code != "" {
			var problem struct{ Error struct{ Code string } }
			if e := json.Unmarshal(w.Body.Bytes(), &problem); e != nil || problem.Error.Code != code {
				t.Fatalf("expected safe code %s, got %s", code, problem.Error.Code)
			}
		}
		if want == 204 {
			cs := w.Result().Cookies()
			if len(cs) != 1 || cs[0].Name != browserCookieName || cs[0].MaxAge >= 0 || !cs[0].Secure || !cs[0].HttpOnly || w.Body.Len() != 0 {
				t.Fatal("cookie not safely cleared")
			}
		}
		return w.ResponseRecorder
	}
	unchanged := func() {
		t.Helper()
		var name, hash string
		if e := app.QueryRow(ctx, "SELECT username,password_hash FROM users WHERE id=$1", id).Scan(&name, &hash); e != nil || name != "aux-alice" || hash != h {
			t.Fatal("credential mutation on failed transaction")
		}
		for _, s := range []session{one, two, foreign} {
			if _, e := svc.Authenticate(ctx, s.secret); e != nil {
				t.Fatal("session revoked on failed transaction", e)
			}
		}
	}
	body := func(current, name, next string) string {
		b, _ := json.Marshal(map[string]string{"current_password": current, "new_username": name, "new_password": next})
		return string(b)
	}
	// Failures must leave password hash, username and both owner sessions unchanged.
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{
		{body(pw, "", ""), 400, "validation_error"},
		{body("WrongFixture1", "aux-renamed", np), 422, "invalid_current_password"},
		{body(pw, "aux-other", np), 409, "account_conflict"},
		{body(pw, "AUX-ALICE", np), 400, "validation_error"},
		{`{"current_password":"OldFixtureA9","new_username":"aux-renamed","extra":true}`, 400, "validation_error"},
	} {
		send(handler, "credentials", tc.body, one, id, "1", tc.status, tc.code)
		unchanged()
	}
	send(handler, "credentials", body(pw, "aux-renamed", np), one, other, "1", 409, "session_account_changed")
	unchanged()
	send(handler, "credentials", body(pw, "aux-renamed", np), one, id, "", 403, "forbidden")
	unchanged()
	exec(admin, "REVOKE UPDATE (username) ON users FROM ylreader_app")
	send(handler, "credentials", body(pw, "aux-renamed", np), one, id, "1", 503, "account_rename_unavailable")
	unchanged()
	exec(admin, "GRANT UPDATE (username) ON users TO ylreader_app")
	// Combined success: UUID preserved, old hash/session rejected, foreign unaffected.
	send(handler, "credentials", body(pw, "aux-renamed", np), one, id, "1", 204, "")
	for _, s := range []session{one, two} {
		if _, e := svc.Authenticate(ctx, s.secret); !errors.Is(e, service.ErrUnauthorized) {
			t.Fatal("old session still authorized")
		}
	}
	if _, e := svc.Authenticate(ctx, foreign.secret); e != nil {
		t.Fatal("other account invalidated")
	}
	for _, c := range [][2]string{{"aux-alice", pw}, {"aux-renamed", pw}, {"aux-alice", np}} {
		if _, _, _, e := svc.Login(ctx, c[0], c[1], false); !errors.Is(e, service.ErrInvalidCredentials) {
			t.Fatal("old credentials accepted")
		}
	}
	one = login("aux-renamed", np, id)
	send(handler, "credentials", body(np, "aux-renamed2", ""), one, id, "1", 204, "")
	one = login("aux-renamed2", np, id)
	send(handler, "credentials", body(np, "", np2), one, id, "1", 204, "")
	one = login("aux-renamed2", np2, id)
	// Legacy endpoints remain usable and revoke their old sessions.
	send(handler, "username", bodyLegacy(np2, "new_username", "aux-final"), one, id, "1", 204, "")
	one = login("aux-final", np2, id)
	send(handler, "password", bodyLegacy(np2, "new_password", pw), one, id, "1", 204, "")
	one = login("aux-final", pw, id)
	if _, e := svc.Authenticate(ctx, one.secret); e != nil {
		t.Fatal("new session not authorized")
	}
	// Existing account limiter still covers the new endpoint.
	limited, e := NewBrowserAuth(svc, origin)
	if e != nil {
		t.Fatal(e)
	}
	fixed := time.Now()
	limited.now = func() time.Time { return fixed }
	lh := NewServer(Deps{}).BrowserHandler(limited)
	for n := 0; n < 7; n++ {
		code, status := "validation_error", 400
		if n == 6 {
			code, status = "rate_limited", 429
		}
		send(lh, "credentials", body(pw, "", ""), one, id, "1", status, code)
	}
}
func bodyLegacy(current, key, value string) string {
	b, _ := json.Marshal(map[string]string{"current_password": current, key: value})
	return string(b)
}
