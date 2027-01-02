package api

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"yreader/backend/internal/api/browsercontract"
	"yreader/backend/internal/repository"
)

func TestShelfProgressPreservesVersionAndOffset(t *testing.T) {
	idx, offset, version := int32(3), int32(120), int64(7)
	book := toAPIBookFromShelf(&repository.BookshelfEntry{
		ProgressChapterIndex: &idx, ProgressCharOffset: &offset, ProgressVersion: &version,
	})
	if book.Progress == nil || book.Progress.Version != 7 || book.Progress.CharOffset != 120 || book.Progress.ChapterIndex != 3 {
		t.Fatalf("progress lost: %+v", book.Progress)
	}
	if book := toAPIBookFromShelf(&repository.BookshelfEntry{}); book.Progress != nil {
		t.Fatal("unread book must not invent progress")
	}
}

func TestIdempotencyKeyContract(t *testing.T) {
	operations := []struct{ method, path string }{
		{"POST", "/api/v1/sources"}, {"POST", "/api/v1/sources/import"}, {"POST", "/api/v1/books"},
		{"PUT", "/api/v1/books/id/progress"}, {"POST", "/api/v1/books/id/cache"},
	}
	for _, op := range operations {
		for _, n := range []int{0, 7, 8, 128, 129} {
			var logs bytes.Buffer
			h := IdempotencyKeyValidation(slog.New(slog.NewJSONHandler(&logs, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
			r := httptest.NewRequest(op.method, op.path, nil)
			r.Header.Set("Idempotency-Key", strings.Repeat("k", n))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			want := 400
			if n >= 8 && n <= 128 {
				want = 204
			}
			if w.Code != want {
				t.Fatalf("%s %s length=%d: %d", op.method, op.path, n, w.Code)
			}
			if want == 204 && !strings.Contains(logs.String(), "idempotency_key") {
				t.Fatal("missing correlation log")
			}
		}
	}
	var logs bytes.Buffer
	h := IdempotencyKeyValidation(slog.New(slog.NewJSONHandler(&logs, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, path := range []string{"/api/v1/books", "/api/v1/healthz"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 204 {
			t.Fatal("absent key must remain optional")
		}
	}
	r := httptest.NewRequest("POST", "/api/v1/books", nil)
	r.Header.Add("Idempotency-Key", "12345678")
	r.Header.Add("Idempotency-Key", "abcdefgh")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal("duplicate keys must be rejected")
	}
}

func TestV2ContentQueryContract(t *testing.T) {
	params := reflect.TypeOf(browsercontract.GetChapterContentParams{})
	for _, rejected := range []string{"SourceId", "Prefetch"} {
		if _, ok := params.FieldByName(rejected); ok {
			t.Fatalf("unsupported query advertised by V2: %s", rejected)
		}
	}
	for _, allowed := range []string{"ChapterIndex", "ChapterId", "Refresh"} {
		if _, ok := params.FieldByName(allowed); !ok {
			t.Fatalf("missing V2 content query: %s", allowed)
		}
	}
}

// TestOpenAPIRouteBidirectionalCoverage enforces 1:1 parity between mounted
// HTTP operations on Server.Handler() and docs/openapi-v2-candidate.yaml (B-NEW-38).
func TestOpenAPIRouteBidirectionalCoverage(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("unable to locate test file")
	}
	specPath := filepath.Join(filepath.Dir(file), "..", "..", "..", "docs", "openapi-v2-candidate.yaml")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec: %v", err)
	}

	specOps := make(map[string]bool)
	pathRe := regexp.MustCompile(`^  (/[^:]+):$`)
	methodRe := regexp.MustCompile(`^    (get|post|put|patch|delete):$`)
	inPaths := false
	curPath := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "paths:" {
			inPaths = true
			continue
		}
		if inPaths && len(line) > 0 && line[0] != ' ' {
			break
		}
		if !inPaths {
			continue
		}
		if m := pathRe.FindStringSubmatch(line); m != nil {
			curPath = m[1]
			continue
		}
		if m := methodRe.FindStringSubmatch(line); m != nil && curPath != "" {
			full := curPath
			if curPath != "/healthz" && curPath != "/readyz" {
				full = "/api/v1" + curPath
			}
			specOps[strings.ToUpper(m[1])+" "+full] = true
		}
	}
	if len(specOps) == 0 {
		t.Fatal("parsed zero OpenAPI operations")
	}

	srv := &Server{log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}
	routes, ok := srv.handler(&BrowserAuth{}).(chi.Routes)
	if !ok {
		t.Fatalf("Server.handler() does not implement chi.Routes")
	}
	mountedOps := make(map[string]bool)
	if err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return nil
		}
		// Only API & health probe routes are covered by the OpenAPI spec (SPA static routes are excluded).
		if strings.HasPrefix(route, "/api/v1/") || route == "/healthz" || route == "/readyz" {
			mountedOps[method+" "+route] = true
		}
		return nil
	}); err != nil {
		t.Fatalf("walk routes: %v", err)
	}

	// Known structural mounts from ChiServerOptions{BaseURL: "/api/v1"}:
	// - /api/v1/healthz and /api/v1/readyz alias root /healthz and /readyz.
	// - POST /api/v1/auth/refresh is a retired V1 stub rejected with 404 by BrowserAuth.
	structuralExempt := map[string]bool{
		"GET /api/v1/healthz":       true,
		"GET /api/v1/readyz":        true,
		"POST /api/v1/auth/refresh": true,
	}

	for op := range mountedOps {
		if structuralExempt[op] {
			continue
		}
		if !specOps[op] {
			t.Errorf("mounted route missing from docs/openapi-v2-candidate.yaml: %s", op)
		}
	}
	for op := range specOps {
		if !mountedOps[op] {
			t.Errorf("OpenAPI operation not mounted on Server.Handler(): %s", op)
		}
	}
}
