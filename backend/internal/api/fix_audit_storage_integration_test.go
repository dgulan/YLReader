//go:build integration

package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

func auditAPIUser(t *testing.T, p *pgxpool.Pool, hash string) (uuid.UUID, string) {
	t.Helper()
	u, name := uuid.New(), "audit_"+uuid.NewString()[:8]
	if _, e := p.Exec(t.Context(), "INSERT INTO users(id,username,password_hash) VALUES($1,$2,$3)", u, name, hash); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { p.Exec(context.Background(), "DELETE FROM users WHERE id=$1", u) })
	return u, name
}
func auditAPISource(t *testing.T, p *pgxpool.Pool, u uuid.UUID) *repository.BookSource {
	t.Helper()
	s := &repository.BookSource{UserID: u, BookSourceURL: "https://fixture.invalid", BookSourceName: "original", Enabled: true, Rules: []byte("{}")}
	if e := repository.NewSourceRepository().Create(t.Context(), p, s); e != nil {
		t.Fatal(e)
	}
	return s
}

type sourceWriteTrace struct {
	hook   func()
	called atomic.Bool
}
type sourceWriteTraceKey struct{}

func (a *sourceWriteTrace) TraceQueryStart(c context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "UPDATE book_sources SET") {
		return context.WithValue(c, sourceWriteTraceKey{}, true)
	}
	return c
}
func (a *sourceWriteTrace) TraceQueryEnd(c context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	if c.Value(sourceWriteTraceKey{}) == true && d.Err == nil && a.called.CompareAndSwap(false, true) {
		a.hook()
	}
}
func TestAuditStorageP2_1UpdateResponse(t *testing.T) {
	p := testutil.TestPool(t)
	uid, _ := auditAPIUser(t, p, "fixture")
	s := auditAPISource(t, p, uid)
	tr := &sourceWriteTrace{hook: func() {
		if _, e := p.Exec(t.Context(), "UPDATE book_sources SET book_source_name='second-writer' WHERE id=$1", s.ID); e != nil {
			t.Error(e)
		}
	}}
	cfg := p.Config()
	cfg.ConnConfig.Tracer = tr
	traced, e := pgxpool.NewWithConfig(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer traced.Close()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/sources/"+s.ID.String(), strings.NewReader(`{"version":`+jsonNumber(s.Version)+`,"book_source_name":"first-writer"}`))
	req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
	rec := httptest.NewRecorder()
	NewServer(Deps{Sources: service.NewSourceService(traced)}).UpdateSource(rec, req, s.ID)
	var got struct {
		Name    string `json:"book_source_name"`
		Version int64  `json:"version"`
	}
	if e = json.Unmarshal(rec.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if !tr.called.Load() || rec.Code != 200 || got.Name != "first-writer" || got.Version != s.Version+1 {
		t.Fatalf("response reflects another write: code=%d name=%q version=%d body=%s", rec.Code, got.Name, got.Version, rec.Body)
	}
	current, e := repository.NewSourceRepository().Get(t.Context(), p, uid, s.ID)
	if e != nil || current.BookSourceName != "second-writer" || current.Version != s.Version+2 {
		t.Fatalf("concurrent fixture failed %+v %v", current, e)
	}
}
func jsonNumber(v int64) string { b, _ := json.Marshal(v); return string(b) }
func TestAuditStorageP2_3SearchAccept(t *testing.T) {
	p := testutil.TestPool(t)
	uid, _ := auditAPIUser(t, p, "fixture")
	s := NewServer(Deps{Search: service.NewSearchService(p, nil, nil)})
	for _, tc := range []struct {
		accept []string
		want   string
	}{
		{[]string{"application/x-ndjson;q=1"}, "application/x-ndjson"},
		{[]string{"application/json;q=0.2, Application/X-NDJSON;q=0.9"}, "application/x-ndjson"},
		{[]string{"application/json;q=1", "application/x-ndjson;q=0.6"}, "application/json"},
		{[]string{"application/x-ndjson;q=0, */*;q=1"}, "application/json"},
		{[]string{"application/x-ndjson"}, "application/x-ndjson"},
	} {
		req := httptest.NewRequest("GET", "/api/v1/search?keyword=x", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
		for _, h := range tc.accept {
			req.Header.Add("Accept", h)
		}
		rec := httptest.NewRecorder()
		s.SearchBooks(rec, req, SearchBooksParams{Keyword: "fixture"})
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), tc.want) {
			t.Errorf("Accept %v => %d %s", tc.accept, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
}
func TestAuditStorageP2_4DebugPreview(t *testing.T) {
	p := testutil.TestPool(t)
	uid, _ := auditAPIUser(t, p, "fixture")
	s := auditAPISource(t, p, uid)
	body, _ := json.Marshal(map[string]any{"rule_type": "content", "rule": "p@text", "variables": map[string]any{"html": "<p>甲乙丙丁</p>"}, "max_preview_bytes": 7})
	req := httptest.NewRequest("POST", "/api/v1/sources/"+s.ID.String()+"/debug", strings.NewReader(string(body)))
	req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
	rec := httptest.NewRecorder()
	NewServer(Deps{Debug: service.NewDebugService(p, nil, nil)}).DebugSourceRule(rec, req, s.ID)
	var got DebugResult
	if e := json.Unmarshal(rec.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if rec.Code != 200 || got.ResultPreview == nil || *got.ResultPreview != "甲乙" {
		t.Fatalf("unbounded or split preview: %d %s", rec.Code, rec.Body)
	}
}
func TestAuditStorageP2_6LogoutAudit(t *testing.T) {
	p := testutil.TestPool(t)
	var has bool
	if e := p.QueryRow(t.Context(), "SELECT to_regclass('public.browser_sessions') IS NOT NULL").Scan(&has); e != nil {
		t.Fatal(e)
	}
	if !has {
		t.Skip("v2 browser sessions schema required")
	}
	pw := "synthetic-audit-test-48!"
	hash, e := service.HashPassword(pw)
	if e != nil {
		t.Fatal(e)
	}
	uid, name := auditAPIUser(t, p, hash)
	sessions, e := service.NewBrowserSessions(p, 30)
	if e != nil {
		t.Fatal(e)
	}
	_, info, secret, e := sessions.Login(t.Context(), name, pw, false)
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewBrowserAuth(sessions, "https://fixture.invalid")
	if e != nil {
		t.Fatal(e)
	}
	audit := &auditUser{}
	req := httptest.NewRequest("POST", "/api/v1/auth/logout", nil)
	req.Host = "fixture.invalid"
	req.TLS = &tls.ConnectionState{}
	req = req.WithContext(context.WithValue(req.Context(), ctxAuditUser, audit))
	req.Header.Set(browserCSRFHeader, "1")
	req.Header.Set("Origin", "https://fixture.invalid")
	req.Header.Set(browserAccountHeader, uid.String())
	req.Header.Set(browserDeviceHeader, info.ID.String())
	req.AddCookie(&http.Cookie{Name: browserCookieName, Value: secret})
	rec := httptest.NewRecorder()
	b.Handler(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != 204 || audit.id != uid {
		t.Fatalf("logout status=%d audit user=%s", rec.Code, audit.id)
	}
}

type auditScalarFetcher struct{ body string }

func (f auditScalarFetcher) Get(_ context.Context, _ string, _ http.Header) (*fetcher.Response, error) {
	return &fetcher.Response{StatusCode: 200, Body: []byte(f.body), FinalURL: "https://fixture.invalid/import"}, nil
}
func TestAuditStorageP2_2BothRoutes(t *testing.T) {
	p := testutil.TestPool(t)
	uid, _ := auditAPIUser(t, p, "fixture")
	for _, raw := range []string{"null", "42", "false", `"scalar"`} {
		s := NewServer(Deps{Sources: service.NewSourceService(p).WithFetcher(auditScalarFetcher{raw})})
		local, _ := json.Marshal(map[string]any{"format": "legado_json", "data": raw})
		req := httptest.NewRequest("POST", "/api/v1/sources/import", strings.NewReader(string(local)))
		req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
		w := httptest.NewRecorder()
		s.ImportSources(w, req, ImportSourcesParams{})
		if w.Code != 400 || !strings.Contains(w.Body.String(), "validation_error") {
			t.Errorf("local scalar %q status=%d body=%s", raw, w.Code, w.Body)
		}
		req = httptest.NewRequest("POST", "/api/v1/sources/import-url", strings.NewReader(`{"url":"https://fixture.invalid/import"}`))
		req = req.WithContext(context.WithValue(req.Context(), ctxUserID, uid))
		w = httptest.NewRecorder()
		s.ImportSourcesFromUrl(w, req, ImportSourcesFromUrlParams{})
		if w.Code != 422 || !strings.Contains(w.Body.String(), "validation_error") {
			t.Errorf("remote scalar %q status=%d body=%s", raw, w.Code, w.Body)
		}
	}
	var count int
	if e := p.QueryRow(t.Context(), "SELECT count(*) FROM book_sources WHERE user_id=$1", uid).Scan(&count); e != nil || count != 0 {
		t.Fatal("invalid payload wrote source", count, e)
	}
}
