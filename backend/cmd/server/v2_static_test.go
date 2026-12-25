package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV2ApplicationShellRouting(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"index.html", "assets/index-deadbeef.js", "sw.js"} {
		if err := os.WriteFile(filepath.Join(root, p), []byte("fixture shell"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		_, _ = w.Write([]byte("{}"))
	})
	handler, err := v2StaticHandler(root, api)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		method, path string
		status       int
		cache, body  string
	}{
		{"GET", "/bookshelf/", 200, "no-cache", "fixture shell"},
		{"GET", "/reader/fixture/", 200, "no-cache", "fixture shell"},
		{"GET", "/admin/", 200, "no-cache", "fixture shell"},
		{"GET", "/settings/accounts/", 200, "no-cache", "fixture shell"},
		{"GET", "/metrics/", 404, "", "page not found"},
		{"GET", "/debug/", 404, "", "page not found"},
		{"GET", "/reader//", 404, "", "page not found"},
		{"GET", "/reader/../", 404, "", "page not found"},
		{"GET", "/assets/missing/", 404, "", "page not found"},
		{"GET", "/sw.js/", 404, "", "page not found"},
		{"GET", "/reader/fixture", 200, "no-cache", "fixture shell"},
		{"GET", "/assets/index-deadbeef.js", 200, "immutable", "fixture shell"},
		{"GET", "/sw.js", 200, "no-cache", "fixture shell"},
		{"GET", "/assets/missing.js", 404, "", "page not found"},
		{"GET", "/api/v1/missing", 404, "", "{}"},
		{"GET", "/metrics", 404, "", "page not found"},
		{"GET", "/debug/pprof", 404, "", "page not found"},
		{"POST", "/reader/fixture", 405, "", "method not allowed"},
	} {
		req := httptest.NewRequest(item.method, item.path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != item.status || !strings.Contains(w.Header().Get("Cache-Control"), item.cache) || !strings.Contains(w.Body.String(), item.body) {
			t.Errorf("v2 shell mismatch %s %s: status %d", item.method, item.path, w.Code)
		}
	}
}
