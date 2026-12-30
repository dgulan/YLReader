//go:build integration

package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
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
	files, e := storage.NewLocalFS(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	streamFixture := &browserStreamFixture{slowStarted: make(chan struct{}, 1), slowCanceled: make(chan struct{}, 1)}
	r2Fixture := &cRuntimeFetcher{jobStarted: make(chan struct{}, 1), jobStopped: make(chan struct{}, 1)}
	r2Jobs := newCRuntimeJobs(app, r2Fixture, files)
	server := NewServer(Deps{Jobs: r2Jobs, Search: service.NewSearchService(app, streamFixture, nil), Books: service.NewBookService(app, files, nil).WithFetcher(browserCoverFixture{}, nil),
		Sources: service.NewSourceService(app).WithFetcher(r2Fixture), Storage: files,
		Import:   service.NewImportService(app, files, nil),
		Content:  service.NewContentService(app, nil, nil, nil, files, nil),
		Progress: service.NewProgressService(app),
	})
	// This lifecycle fixture deliberately crosses login scenarios rapidly. The
	// dedicated rate-limit fixture below measures real rejection independently.
	var countLogin atomic.Int64
	startLogin := time.Now()
	adapter.now = func() time.Time { return startLogin.Add(time.Duration(countLogin.Add(1)) * 6 * time.Second) }
	ts.Config.Handler = server.BrowserHandler(adapter)
	ts.StartTLS()
	t.Cleanup(ts.Close)
	client := ts.Client()
	client.Timeout = 8 * time.Second
	receipts := make(map[string]service.BrowserPrincipal)
	h := func(t *testing.T, method, path, body string, cookie *http.Cookie, sendOrigin, csrf string, edit func(http.Header)) (*http.Response, []byte) {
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
			if p, ok := receipts[cookie.Value]; ok && !(method == "GET" && path == "auth/me") {
				r.Header.Set(browserAccountHeader, p.UserID.String())
				r.Header.Set(browserDeviceHeader, p.DeviceSessionID.String())
			}
		}
		if edit != nil {
			edit(r.Header)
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
		r, b := h(t, method, path, body, cookie, o, csrf, nil)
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
		values := response.Header.Values(browserDeviceHeader)
		if len(values) != 1 {
			t.Fatal("login must return exactly one device session header")
		}
		device, err := uuid.Parse(values[0])
		if err != nil || device == uuid.Nil || device.String() != values[0] {
			t.Fatal("invalid device session receipt")
		}
		receipts[c.Value] = service.BrowserPrincipal{UserID: a, DeviceSessionID: device}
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
	if receipts[tmp.Value] != p1 || receipts[pers.Value] != p2 || receipts[foreign.Value] != p3 {
		t.Fatal("login receipt does not identify the cookie's session")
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
		me, _ := expect(200, "GET", "auth/me", "", pers, "", "")
		if ids := me.Header.Values(browserDeviceHeader); len(ids) != 1 || ids[0] != p2.DeviceSessionID.String() {
			t.Fatal("headerless recovery must return the current device session")
		}
	}
	if !bounds(p2.DeviceSessionID, 30*24*time.Hour).Equal(exp) {
		t.Fatal("sliding extension")
	}
	expect(401, "GET", "books", "", nil, "", "")
	expect(404, "POST", "auth/refresh", "", nil, origin, "1")
	// The second login replaced the shared cookie. A stale tab still has
	// the first login's device ID, even though the account is unchanged.
	for _, route := range []struct{ method, path string }{
		{"GET", "books"}, {"POST", "books"}, {"DELETE", "auth/sessions"},
		{"GET", "auth/sessions"}, {"POST", "auth/logout"},
	} {
		for _, tc := range []struct {
			name string
			edit func(http.Header)
		}{
			{"missing-device", func(h http.Header) { h.Del(browserDeviceHeader) }},
			{"duplicate-device", func(h http.Header) { h.Add(browserDeviceHeader, p2.DeviceSessionID.String()) }},
			{"old-tab", func(h http.Header) { h.Set(browserDeviceHeader, p1.DeviceSessionID.String()) }},
			{"missing-account", func(h http.Header) { h.Del(browserAccountHeader) }},
			{"duplicate-account", func(h http.Header) { h.Add(browserAccountHeader, alice.String()) }},
			{"foreign-account", func(h http.Header) { h.Set(browserAccountHeader, bob.String()) }},
		} {
			t.Run(route.method+"/"+route.path+"/"+tc.name, func(t *testing.T) {
				resp, data := h(t, route.method, route.path, "", pers, origin, "1", tc.edit)
				var problem struct{ Error struct{ Code string } }
				if resp.StatusCode != 409 || json.Unmarshal(data, &problem) != nil || problem.Error.Code != "session_account_changed" {
					t.Fatalf("expected 409 session_account_changed, got %d %q", resp.StatusCode, problem.Error.Code)
				}
				if len(resp.Cookies()) != 0 {
					t.Fatal("rejected request changed the shared cookie")
				}
			})
		}
	}
	expect(200, "GET", "books", "", pers, "", "")
	expect(200, "GET", "auth/me", "", pers, "", "")
	expect(403, "POST", "auth/logout", "", pers, origin, "")
	expect(403, "POST", "auth/logout", "", nil, "", "1")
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
	var sourceA, sourceB uuid.UUID
	for _, fixture := range []struct {
		user uuid.UUID
		name string
		id   *uuid.UUID
	}{{alice, "Source Alice", &sourceA}, {bob, "Source Bob", &sourceB}} {
		if e := app.QueryRow(ctx, "INSERT INTO book_sources(user_id,book_source_url,book_source_name) VALUES($1,$2,$3) RETURNING id",
			fixture.user, "https://fixture.invalid/"+fixture.name[len(fixture.name)-3:], fixture.name).Scan(fixture.id); e != nil {
			t.Fatal(e)
		}
	}
	sp := repository.NewSourceHealthRepository()
	if e := sp.RecordFailure(ctx, app, alice, sourceA, repository.FailureKindTimeout, "synthetic", "fixture only", time.Minute); e != nil {
		t.Fatal(e)
	}
	if e := sp.RecordSuccess(ctx, app, alice, sourceA, 12); e != nil {
		t.Fatal(e)
	}
	pathSource := "sources/" + sourceA.String()
	expect(200, "PUT", pathSource, "{\"version\":1,\"book_source_name\":\"Source Alice edit\"}", tmp, origin, "1")
	expect(409, "PUT", pathSource, "{\"version\":1,\"book_source_name\":\"stale\"}", tmp, origin, "1")
	expect(404, "PUT", pathSource, "{\"version\":2,\"book_source_name\":\"foreign\"}", foreign, origin, "1")
	_, ex := expect(200, "GET", "sources/export", "", tmp, "", "")
	if !bytes.Contains(ex, []byte("Source Alice edit")) || bytes.Contains(ex, []byte("Source Bob")) {
		t.Fatal("export did not scope the actual result to the authenticated owner")
	}
	br := repository.NewBookRepository()
	if e := br.TouchLastRead(ctx, app, alice, book); e != nil {
		t.Fatal(e)
	}
	if e := br.UpdateTOCMeta(ctx, app, alice, book, 2, "Fixture chapter", nil); e != nil {
		t.Fatal(e)
	}
	if e := br.UpdateCover(ctx, app, alice, book, "https://fixture.invalid/cover.png"); e != nil {
		t.Fatal(e)
	}
	pathBook := "books/" + book.String()
	expect(200, "PATCH", pathBook, "{\"version\":1,\"name\":\"Fixture A edit\"}", tmp, origin, "1")
	expect(409, "PATCH", pathBook, "{\"version\":1,\"name\":\"stale\"}", tmp, origin, "1")
	expect(404, "PATCH", pathBook, "{\"version\":2,\"name\":\"foreign\"}", foreign, origin, "1")
	// As contracted, book/source edit uses body version; the distinct progress
	// route still requires If-Match. Do not change the public edit protocol.
	expect(428, "PUT", pathBook+"/progress", "{}", tmp, origin, "1")
	uploaded, e := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/books/import?filename=YLB-fixture.txt", strings.NewReader("第一章 合成\n\n只属于甲读者的正文\n\n第二章 测试\n\n不含外部数据\n"))
	if e != nil {
		t.Fatal(e)
	}
	uploaded.AddCookie(tmp)
	uploaded.Header.Set("Origin", origin)
	uploaded.Header.Set(browserCSRFHeader, "1")
	uploaded.Header.Set(browserAccountHeader, alice.String())
	uploaded.Header.Set(browserDeviceHeader, p1.DeviceSessionID.String())
	uploaded.Header.Set("Content-Type", "application/octet-stream")
	uploadResp, e := client.Do(uploaded)
	if e != nil {
		t.Fatal(e)
	}
	var imported BookImportResult
	e = json.NewDecoder(uploadResp.Body).Decode(&imported)
	uploadResp.Body.Close()
	if uploadResp.StatusCode != 201 || e != nil || imported.Book.Id == uuid.Nil {
		t.Fatalf("actual local TXT import returned %d", uploadResp.StatusCode)
	}
	bodyPath := "books/" + imported.Book.Id.String() + "/content?chapter_index=0"
	_, content := expect(200, "GET", bodyPath, "", tmp, "", "")
	if !bytes.Contains(content, []byte("只属于甲读者的正文")) {
		t.Fatal("real chapter response missing expected text")
	}
	expect(404, "GET", bodyPath, "", foreign, "", "")
	for idx, version := range []string{"\"1\"", "\"1\""} {
		req, e := http.NewRequestWithContext(ctx, "PUT", ts.URL+"/api/v1/books/"+imported.Book.Id.String()+"/progress", strings.NewReader("{\"chapter_index\":0,\"char_offset\":2}"))
		if e != nil {
			t.Fatal(e)
		}
		req.AddCookie(tmp)
		req.Header.Set("Origin", origin)
		req.Header.Set(browserCSRFHeader, "1")
		req.Header.Set(browserAccountHeader, alice.String())
		req.Header.Set(browserDeviceHeader, p1.DeviceSessionID.String())
		req.Header.Set("If-Match", version)
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if idx == 0 && resp.StatusCode != 200 {
			t.Fatalf("current If-Match failed: %d", resp.StatusCode)
		}
		if idx == 1 && (resp.StatusCode != 409 || !bytes.Contains(data, []byte("progress_conflict"))) {
			t.Fatalf("stale If-Match failed: %d", resp.StatusCode)
		}
	}
	t.Log("actual reading progress If-Match accepts current and rejects a stale replay")
	// Exercise the real NDJSON route and upstream cancellation without any
	// external socket. Receive the fast group while a second source is held.
	const searchRules = "{\"searchUrl\":\"/search\",\"ruleSearch\":{\"bookList\":\"article\",\"name\":\"a@text\",\"bookUrl\":\"a@href\"}}"
	for _, f := range []struct {
		name, host string
		weight     int
	}{{"FixtureFast", "fast", 500}, {"FixtureSlow", "slow", 400}} {
		exec(app, "INSERT INTO book_sources(user_id,book_source_url,book_source_name,rules,weight) VALUES($1,$2,$3,$4::jsonb,$5)",
			alice, "https://"+f.host+".fixture.invalid", f.name, searchRules, f.weight)
	}
	searchCtx, stopSearch := context.WithCancel(ctx)
	defer stopSearch()
	raised, e := url.Parse(ts.URL)
	if e != nil {
		t.Fatal(e)
	}
	// Closed real TLS relay: verification trusts only the owned App cert.
	// Rewriting the upstream Host is explicit, not inferred from client headers.
	relay := httptest.NewTLSServer(&httputil.ReverseProxy{
		Transport:     ts.Client().Transport,
		FlushInterval: -1,
		Rewrite:       func(x *httputil.ProxyRequest) { x.SetURL(raised) },
	})
	defer relay.Close()
	searchReq, e := http.NewRequestWithContext(searchCtx, "GET", relay.URL+"/api/v1/search?keyword=fixture&scan=true", nil)
	if e != nil {
		t.Fatal(e)
	}
	searchReq.AddCookie(tmp)
	searchReq.Header.Set(browserAccountHeader, alice.String())
	searchReq.Header.Set(browserDeviceHeader, p1.DeviceSessionID.String())
	searchReq.Header.Set("Accept", "application/x-ndjson")
	searchResp, e := relay.Client().Do(searchReq)
	if e != nil {
		t.Fatal(e)
	}
	defer searchResp.Body.Close()
	if searchResp.StatusCode != 200 || searchResp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("wrong actual stream response %d", searchResp.StatusCode)
	}
	scan := bufio.NewScanner(searchResp.Body)
	foundGroup := false
	for scan.Scan() {
		var ev searchEvent
		if e := json.Unmarshal(scan.Bytes(), &ev); e != nil {
			t.Fatal(e)
		}
		if ev.Type == "done" {
			t.Fatal("stream unexpectedly completed before canceled fixture")
		}
		if ev.Type == "group" && ev.Group != nil && ev.Group.SourceName == "FixtureFast" {
			foundGroup = true
			break
		}
	}
	if !foundGroup {
		t.Fatal("progressive fast source group did not flush")
	}
	select {
	case <-streamFixture.slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking synthetic source did not start")
	}
	stopSearch()
	searchResp.Body.Close()
	select {
	case <-streamFixture.slowCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("client disconnect did not cancel upstream context")
	}
	t.Log("real authenticated HTTPS TLS relay NDJSON flush and upstream cancellation verified")
	t.Run("R2-import-product-route", func(t *testing.T) { runCRuntimeImport(t, expect, origin, tmp, foreign, app, alice) })
	t.Run("R2-job-product-route", func(t *testing.T) {
		runCRuntimeJob(t, expect, origin, tmp, foreign, app, alice, r2Fixture, r2Jobs, files)
	})
	t.Log("real source repository + service/HTTP body CAS, protected export, TXT import and private chapter verified")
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
	for name, cookie := range map[string]*http.Cookie{"missing": nil, "expired": foreign, "revoked": tmp} {
		t.Run("logout/"+name, func(t *testing.T) {
			resp, data := h(t, "POST", "auth/logout", "", cookie, origin, "1", func(h http.Header) {
				h.Del(browserAccountHeader)
				h.Del(browserDeviceHeader)
			})
			cs := resp.Cookies()
			if resp.StatusCode != 204 || len(data) != 0 || len(cs) != 1 || cs[0].Name != browserCookieName ||
				cs[0].MaxAge >= 0 || cs[0].Path != "/" || !cs[0].Secure || !cs[0].HttpOnly {
				t.Fatalf("expected 204 and cleared cookie, got %d, cookies=%d", resp.StatusCode, len(cs))
			}
		})
	}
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
	// The actual periodic worker must discard only expired/revoked rows.
	keep := login("bob", true)
	pruneCtx, stopPrune := context.WithCancel(ctx)
	defer stopPrune()
	aDone, bDone := make(chan struct{}), make(chan struct{})
	ticks := make(chan error, 4)
	go func() {
		defer close(aDone)
		svc.RunPruning(pruneCtx, 10*time.Millisecond, func(e error) {
			select {
			case ticks <- e:
			default:
			}
		})
	}()
	go func() { defer close(bDone); svc.RunPruning(pruneCtx, 10*time.Millisecond, nil) }()
	// With two prune workers the first callback can precede the other
	// transaction committing. Keep the same assertion, wait for the row.
	pruneDeadline := time.NewTimer(3 * time.Second)
	defer pruneDeadline.Stop()
waitPrune:
	for {
		select {
		case e := <-ticks:
			if e != nil {
				t.Fatal(e)
			}
			var remain int
			if e := app.QueryRow(ctx, "SELECT count(*) FROM browser_sessions WHERE id=$1", p3.DeviceSessionID).Scan(&remain); e != nil {
				t.Fatal(e)
			} else if remain == 0 {
				break waitPrune
			}
		case <-pruneDeadline.C:
			t.Fatal("maintenance did not prune expired row before deadline")
		}
	}
	stopPrune()
	for _, d := range []chan struct{}{aDone, bDone} {
		select {
		case <-d:
		case <-time.After(3 * time.Second):
			t.Fatal("maintenance did not stop")
		}
	}
	var remaining int
	if e := app.QueryRow(ctx, "SELECT count(*) FROM browser_sessions WHERE id=$1", p3.DeviceSessionID).Scan(&remaining); e != nil || remaining != 0 {
		t.Fatal("expired row not pruned")
	}
	expect(200, "GET", "auth/me", "", keep, "", "")
	t.Log("real private PG and local TLS: cookie opt-in/lifetime, CSRF, account scope, expiry, revoke, password/disable, login isolation passed")
}

type browserCoverFixture struct{}

func (browserCoverFixture) Get(_ context.Context, addr string, _ http.Header) (*fetcher.Response, error) {
	if addr != "https://fixture.invalid/cover.png" {
		return nil, errors.New("unexpected fixture address")
	}
	return &fetcher.Response{StatusCode: 200, Body: []byte("\x89PNG\r\n\x1a\nfixture")}, nil
}

type browserStreamFixture struct{ slowStarted, slowCanceled chan struct{} }

func (f *browserStreamFixture) Get(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	if strings.HasPrefix(target, "https://slow.fixture.invalid/") {
		select {
		case f.slowStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case f.slowCanceled <- struct{}{}:
		default:
		}
		return nil, ctx.Err()
	}
	if strings.HasPrefix(target, "https://fast.fixture.invalid/") {
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<article><a href='/book'>Fixture</a></article>")}, nil
	}
	return nil, errors.New("zero-network fixture refused unplanned source")
}

func TestBatch7YLB044ExpiredAndNULPostgres(t *testing.T) {
	socket := os.Getenv("YLB7_PG_SOCKET")
	if socket == "" {
		t.Skip("dedicated Batch7 PostgreSQL fixture not configured")
	}
	if !strings.HasPrefix(socket, "/tmp/ylb7.") || !strings.HasSuffix(socket, "/pg") {
		t.Fatal("unexpected synthetic socket")
	}
	pool, err := pgxpool.New(t.Context(), "host="+socket+" user=postgres dbname=ylb7_fixture sslmode=disable connect_timeout=2")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var unix bool
	if err = pool.QueryRow(t.Context(), "SELECT inet_server_addr() IS NULL").Scan(&unix); err != nil || !unix {
		t.Fatal("not a local socket fixture")
	}
	svc, err := service.NewBrowserSessions(pool, 30)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBrowserAuth(svc, "https://fixture.invalid")
	if err != nil {
		t.Fatal(err)
	}
	h := b.Handler(http.NotFoundHandler())
	key := bytes.Repeat([]byte{42}, 32)
	digest := sha256.Sum256(key)
	var id uuid.UUID
	if err = pool.QueryRow(t.Context(), "INSERT INTO users(username,password_hash) VALUES('batch7-fixture','synthetic-not-used') RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(t.Context(), "INSERT INTO browser_sessions(user_id,secret_hash,persistent,created_at,expires_at) VALUES($1,$2,false,now()-interval '2 hours',now()-interval '1 hour')", id, digest[:]); err != nil {
		t.Fatal(err)
	}
	send := func(path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host = "fixture.invalid"
		r.TLS = &tls.ConnectionState{}
		r.Header.Set("Origin", "https://fixture.invalid")
		r.Header.Set(browserCSRFHeader, "1")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := deadlineRecorder{httptest.NewRecorder()}
		h.ServeHTTP(w, r)
		return w.ResponseRecorder
	}
	t.Run("NUL", func(t *testing.T) {
		w := send("/api/v1/auth/login", `{"username":"bad\u0000name","password":"synthetic"}`, nil)
		if w.Code != 401 {
			t.Errorf("NUL username status=%d want=401", w.Code)
		}
	})
	t.Run("expired", func(t *testing.T) {
		w := send("/api/v1/auth/logout", "", &http.Cookie{Name: browserCookieName, Value: base64.RawURLEncoding.EncodeToString(key)})
		cs := w.Result().Cookies()
		if w.Code != 204 || len(cs) != 1 || cs[0].Name != browserCookieName || cs[0].MaxAge >= 0 || !cs[0].Secure || !cs[0].HttpOnly || cs[0].Path != "/" {
			t.Errorf("expired cookie not cleared: status=%d cookies=%d", w.Code, len(cs))
		}
	})
	if _, err = pool.Exec(t.Context(), "DELETE FROM users WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
}
