//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/service"
)

func TestBrowserSessionV2IsolatedHTTPS(t *testing.T) {
	dir := os.Getenv("YLREADER_B_V2_TEST_SOCKET")
	if dir == "" {
		t.Skip("stage B private PostgreSQL test instance not configured")
	}
	i, err := os.Stat(dir)
	if err != nil || filepath.Clean(dir) != dir || !strings.HasPrefix(dir, "/tmp/ylb-v2.") || !i.IsDir() || i.Mode().Perm() != 0700 {
		t.Fatal("invalid private PostgreSQL socket directory")
	}
	port, err := strconv.Atoi(os.Getenv("YLREADER_B_V2_TEST_PORT"))
	if err != nil || port < 54000 || port > 55999 {
		t.Fatal("invalid private socket port")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	connect := func(user, db string) *pgxpool.Pool {
		c, e := pgxpool.ParseConfig("host=" + dir + " port=" + strconv.Itoa(port) + " user=" + user + " dbname=" + db + " sslmode=disable connect_timeout=3")
		if e != nil || c.ConnConfig.Host != dir || c.ConnConfig.Database != db || c.ConnConfig.User != user || len(c.ConnConfig.Fallbacks) != 0 {
			t.Fatal("invalid PostgreSQL connection configuration")
		}
		p, e := pgxpool.NewWithConfig(ctx, c)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(p.Close)
		return p
	}
	admin := connect("wongcan", "postgres")
	var socket string
	var unix bool
	if err = admin.QueryRow(ctx, "SELECT current_setting('unix_socket_directories'),inet_server_addr() IS NULL").Scan(&socket, &unix); err != nil || socket != dir || !unix {
		t.Fatal("wrong PostgreSQL instance")
	}
	exec := func(p *pgxpool.Pool, stmt string, args ...any) {
		t.Helper()
		if _, e := p.Exec(ctx, stmt, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(admin, "CREATE DATABASE ylb_browser_fixture OWNER ylreader_migrator")
	exec(admin, "REVOKE TEMPORARY,CREATE ON DATABASE ylb_browser_fixture FROM PUBLIC")
	migrator := connect("ylreader_migrator", "ylb_browser_fixture")
	app := connect("ylreader_app", "ylb_browser_fixture")
	if err = migration.UpV2(ctx, migrator); err != nil {
		t.Fatal(err)
	}
	if _, err = migration.CheckV2(ctx, app); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []int{0, 91} {
		if _, e := service.NewBrowserSessions(app, invalid); e == nil {
			t.Fatalf("accepted invalid day count %d", invalid)
		}
	}
	var alice, bob uuid.UUID
	const pw = "synthetic-stage-b-fixture-pass"
	hash, err := service.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []struct {
		name string
		id   *uuid.UUID
	}{{"alice", &alice}, {"bob", &bob}} {
		if err = app.QueryRow(ctx, "INSERT INTO users(username,password_hash) VALUES($1,$2) RETURNING id", data.name, hash).Scan(data.id); err != nil {
			t.Fatal(err)
		}
	}
	svc, err := service.NewBrowserSessions(app, service.DefaultBrowserPersistenceDays)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(nil)
	origin := "https://" + ts.Listener.Addr().String()
	adapter, err := NewBrowserAuth(svc, origin)
	if err != nil {
		t.Fatal(err)
	}
	var book uuid.UUID
	if err = app.QueryRow(ctx, "INSERT INTO books(user_id,name,normalized_name,cover_url) VALUES($1,'Fixture A','fixture a','https://fixture.invalid/cover.png') RETURNING id", alice).Scan(&book); err != nil {
		t.Fatal(err)
	}
	exec(app, "INSERT INTO books(user_id,name,normalized_name) VALUES($1,'Fixture B','fixture b')", bob)
	server := NewServer(Deps{Books: service.NewBookService(app, nil, nil).WithFetcher(browserCoverFixture{}, nil)})
	ts.Config.Handler = server.BrowserHandler(adapter)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	client := ts.Client()
	client.Timeout = 8 * time.Second
	owners := make(map[string]uuid.UUID)
	var overrideOwner uuid.UUID
	h := func(method, path, body string, cookie *http.Cookie, sendOrigin, csrf string) (*http.Response, []byte) {
		t.Helper()
		r, e := http.NewRequestWithContext(ctx, method, ts.URL+"/api/v1/"+path, strings.NewReader(body))
		if e != nil {
			t.Fatal(e)
		}
		if sendOrigin != "" {
			r.Header.Set("Origin", sendOrigin)
		}
		if csrf != "" {
			r.Header.Set(browserCSRFHeader, csrf)
		}
		if cookie != nil {
			r.AddCookie(cookie)
			if owner := owners[cookie.Value]; owner != uuid.Nil {
				if overrideOwner != uuid.Nil {
					owner = overrideOwner
				}
				r.Header.Set(browserAccountHeader, owner.String())
			}
		}
		resp, e := client.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			t.Fatal("authenticated boundary not private no-store")
		}
		return resp, b
	}
	expect := func(code int, method, path, body string, cookie *http.Cookie, o, csrf string) (*http.Response, []byte) {
		t.Helper()
		r, b := h(method, path, body, cookie, o, csrf)
		if r.StatusCode != code {
			t.Fatalf("%s %s: wanted %d got %d", method, path, code, r.StatusCode)
		}
		return r, b
	}
	body := func(name string, remember bool) string {
		out, _ := json.Marshal(map[string]any{"username": name, "password": pw, "remember": remember})
		return string(out)
	}
	login := func(name string, remember bool) *http.Cookie {
		t.Helper()
		response, data := expect(http.StatusOK, "POST", "auth/login", body(name, remember), nil, origin, "1")
		cs := response.Cookies()
		if len(cs) != 1 {
			t.Fatal("expected exactly one product session cookie")
		}
		c := cs[0]
		if c.Name != browserCookieName || !c.HttpOnly || !c.Secure || c.Domain != "" || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
			t.Fatal("unsafe cookie attributes")
		}
		if bytes.Contains(data, []byte(c.Value)) || bytes.Contains(data, []byte("access_token")) || bytes.Contains(data, []byte("refresh_token")) {
			t.Fatal("secret leaked in JSON")
		}
		if (c.MaxAge > 0) != remember || (!c.Expires.IsZero()) != remember {
			t.Fatal("cookie lifetime does not follow opt-in")
		}
		a := alice
		if name == "bob" {
			a = bob
		}
		owners[c.Value] = a
		return c
	}
	expect(403, "POST", "auth/login", body("alice", false), nil, origin, "")
	expect(403, "POST", "auth/login", body("alice", false), nil, "https://other.invalid", "1")
	expect(403, "POST", "auth/login", body("alice", false), nil, "", "1")
	expect(401, "POST", "auth/login", "{\"username\":\"alice\",\"password\":\"wrong\"}", nil, origin, "1")
	tmp := login("alice", false)
	pers := login("alice", true)
	foreign := login("bob", true)
	if tmp.Value == pers.Value {
		t.Fatal("login reused an existing credential")
	}
	p1, err := svc.Authenticate(ctx, tmp.Value)
	if err != nil || p1.UserID != alice {
		t.Fatal("valid temporary credential not bound to owner")
	}
	p2, err := svc.Authenticate(ctx, pers.Value)
	if err != nil || p2.DeviceSessionID == p1.DeviceSessionID {
		t.Fatal("device identity not independent")
	}
	p3, err := svc.Authenticate(ctx, foreign.Value)
	if err != nil || p3.UserID != bob {
		t.Fatal("valid foreign account authentication failed")
	}
	bounds := func(id uuid.UUID, want time.Duration) time.Time {
		var c, e time.Time
		var d int
		if err := app.QueryRow(ctx, "SELECT created_at,expires_at,octet_length(secret_hash) FROM public.browser_sessions WHERE id=$1", id).Scan(&c, &e, &d); err != nil || e.Sub(c) != want || d != 32 {
			t.Fatal("database lifetime or digest invariant not met")
		}
		return e
	}
	bounds(p1.DeviceSessionID, 24*time.Hour)
	exp := bounds(p2.DeviceSessionID, 30*24*time.Hour)
	for _, n := range []int{1, 90} {
		serviceN, e := service.NewBrowserSessions(app, n)
		if e != nil {
			t.Fatal(e)
		}
		_, si, _, e := serviceN.Login(ctx, "alice", pw, true)
		if e != nil {
			t.Fatal(e)
		}
		bounds(si.ID, time.Duration(n)*24*time.Hour)
	}
	for n := 0; n < 2; n++ {
		expect(200, "GET", "auth/me", "", pers, "", "")
	}
	if !bounds(p2.DeviceSessionID, 30*24*time.Hour).Equal(exp) {
		t.Fatal("sliding extension")
	}
	expect(401, "GET", "books", "", nil, "", "")
	overrideOwner = bob
	expect(409, "GET", "books", "", tmp, "", "")
	expect(409, "POST", "auth/logout", "", tmp, origin, "1")
	overrideOwner = uuid.Nil
	_, b := expect(200, "GET", "books", "", tmp, "", "")
	if !bytes.Contains(b, []byte("Fixture A")) || bytes.Contains(b, []byte("Fixture B")) {
		t.Fatal("actual bookshelf handler returned a foreign account projection")
	}
	_, b = expect(200, "GET", "books", "", foreign, "", "")
	if !bytes.Contains(b, []byte("Fixture B")) || bytes.Contains(b, []byte("Fixture A")) {
		t.Fatal("actual bookshelf handler returned a foreign account projection")
	}
	coverPath := "books/" + book.String() + "/cover"
	r, b := expect(200, "GET", coverPath, "", tmp, "", "")
	if r.Header.Get("Content-Type") != "image/png" || len(b) == 0 {
		t.Fatal("actual protected cover route did not return the fixture image")
	}
	expect(404, "GET", coverPath, "", foreign, "", "")
	_, b = expect(200, "GET", "auth/sessions", "", pers, "", "")
	if bytes.Contains(b, []byte(p3.DeviceSessionID.String())) {
		t.Fatal("session inventory enumerated another account")
	}
	// Non-owning account and nonexistent targets are idempotent, while the
	// owner's live cookie continues to authenticate. No credentials in the target.
	expect(204, "DELETE", "auth/sessions/"+p3.DeviceSessionID.String(), "", pers, origin, "1")
	expect(204, "DELETE", "auth/sessions/"+uuid.NewString(), "", pers, origin, "1")
	expect(200, "GET", "auth/me", "", foreign, "", "")
	expect(403, "POST", "auth/logout", "", tmp, "https://other.invalid", "1")
	expect(200, "GET", "auth/me", "", tmp, "", "")
	expect(204, "POST", "auth/logout", "", tmp, origin, "1")
	expect(204, "POST", "auth/logout", "", tmp, origin, "1")
	expect(401, "GET", "auth/me", "", tmp, "", "")
	expect(200, "GET", "auth/me", "", pers, "", "")
	// Absolute expiry uses PostgreSQL statement time, including equality.
	exec(migrator, "UPDATE browser_sessions SET created_at=statement_timestamp()-interval '1 day',expires_at=statement_timestamp() WHERE id=$1", p3.DeviceSessionID)
	expect(401, "GET", "auth/me", "", foreign, "", "")
	// Transaction rollback must preserve an otherwise good session.
	tx, e := migrator.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec(ctx, "UPDATE users SET is_disabled=true WHERE id=$1", alice); e != nil {
		t.Fatal(e)
	}
	if e = tx.Rollback(ctx); e != nil {
		t.Fatal(e)
	}
	expect(200, "GET", "auth/me", "", pers, "", "")
	exec(migrator, "UPDATE users SET is_disabled=true WHERE id=$1", alice)
	expect(401, "GET", "auth/me", "", pers, "", "")
	expect(401, "POST", "auth/login", body("alice", true), nil, origin, "1")
	exec(migrator, "UPDATE users SET is_disabled=false WHERE id=$1", alice)
	expect(401, "GET", "auth/me", "", pers, "", "")
	one := login("alice", false)
	newHash, e := service.HashPassword("stage-b-alternate-fixture")
	if e != nil {
		t.Fatal(e)
	}
	exec(migrator, "UPDATE users SET password_hash=$1 WHERE id=$2", newHash, alice)
	expect(401, "GET", "auth/me", "", one, "", "")
	_, _, _, e = svc.Login(ctx, "alice", pw, false)
	if !errors.Is(e, service.ErrInvalidCredentials) {
		t.Fatal("old password still valid")
	}
	exec(migrator, "UPDATE users SET password_hash=$1 WHERE id=$2", hash, alice)
	one = login("alice", false)
	two := login("alice", true)
	expect(204, "DELETE", "auth/sessions", "", one, origin, "1")
	expect(401, "GET", "auth/me", "", one, "", "")
	expect(401, "GET", "auth/me", "", two, "", "")
	// A non-TLS request is never made trustworthy by client forwarding data.
	dest, _ := url.Parse(origin)
	req := httptest.NewRequest("POST", "http://"+dest.Host+"/api/v1/auth/login", strings.NewReader(body("alice", false)))
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Origin", origin)
	req.Header.Set(browserCSRFHeader, "1")
	rec := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatal("untrusted proxy header supplied TLS admission")
	}
	t.Log("real private PG and local TLS: cookie opt-in/lifetime, CSRF, account scope, expiry, revoke, password/disable, login isolation passed")
}

type browserCoverFixture struct{}

func (browserCoverFixture) Get(_ context.Context, addr string, _ http.Header) (*fetcher.Response, error) {
	if addr != "https://fixture.invalid/cover.png" {
		return nil, errors.New("unexpected fixture address")
	}
	return &fetcher.Response{StatusCode: 200, Body: []byte("\x89PNG\r\n\x1a\nfixture")}, nil
}
