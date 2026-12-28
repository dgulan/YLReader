package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// A shell may be served by an older release after rollback. Its modification
// time is no longer a version identity: even equal mtimes can mean different bytes.
func TestV2ShellContentValidatorsAcrossVersions(t *testing.T) {
	root := t.TempDir()
	initial := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	write := func(name, body string, mtime time.Time) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", "shell-v13", initial)
	write("sw.js", "worker-v13", initial)
	handler, err := v2StaticHandler(root, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	get := func(path, tag, ims string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if tag != "" {
			r.Header.Set("If-None-Match", tag)
		}
		if ims != "" {
			r.Header.Set("If-Modified-Since", ims)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		path, name, newBody string
		mtime               time.Time
	}{
		{"/sw.js", "sw.js", "worker-v12", initial.Add(-24 * time.Hour)},
		{"/reader/a", "index.html", "shell-equal-time-v14", initial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := get(tc.path, "", "")
			oldTag := old.Header().Get("ETag")
			if oldTag == "" || strings.HasPrefix(oldTag, "W/") || old.Header().Get("Last-Modified") != "" {
				t.Errorf("shell requires strong content ETag and no mtime validator; etag=%q last-modified=%q", oldTag, old.Header().Get("Last-Modified"))
			}
			write(tc.name, tc.newBody, tc.mtime)
			ims := initial.Format(http.TimeFormat)
			newer := get(tc.path, oldTag, ims)
			if newer.Code != 200 || newer.Body.String() != tc.newBody {
				t.Errorf("changed bytes despite stale/equal mtime must return 200: got %d %q", newer.Code, newer.Body.String())
			}
			newTag := newer.Header().Get("ETag")
			if newTag == "" || newTag == oldTag {
				t.Errorf("changed bytes did not produce new ETag: %q", newTag)
			}
			if w := get(tc.path, "", ims); w.Code != 200 || w.Body.String() != tc.newBody {
				t.Errorf("IMS-only must not suppress changed shell: got %d %q", w.Code, w.Body.String())
			}
			if w := get(tc.path, newTag, ims); w.Code != 304 || w.Body.Len() != 0 {
				t.Errorf("matching content validator must return 304: got %d body=%q", w.Code, w.Body.String())
			}
		})
	}
	// Same index bytes/ETag for canonical root and SPA route; redirect is unchanged.
	if a, b := get("/", "", ""), get("/bookshelf/", "", ""); a.Code != 200 || a.Header().Get("ETag") != b.Header().Get("ETag") || a.Body.String() != b.Body.String() {
		t.Error("SPA and canonical shell identity diverged")
	}
	if w := get("/index.html", "", ""); w.Code != 301 || w.Header().Get("Location") != "./" {
		t.Errorf("index redirect changed: %d %q", w.Code, w.Header().Get("Location"))
	}
}
