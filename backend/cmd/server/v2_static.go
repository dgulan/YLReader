package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The API and probes never fall back to index.html. The immutable cache
// policy applies only to paths in the Vite assets tree, never sessions.
func v2StaticHandler(root string, apiHandler http.Handler) (http.Handler, error) {
	base, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(filepath.Join(base, "index.html"))
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("v2 application shell unavailable")
	}
	files := os.DirFS(base)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/api" || strings.HasPrefix(p, "/api/") || p == "/healthz" || p == "/readyz" {
			apiHandler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data: https: http:; connect-src 'self'; worker-src 'self'; frame-ancestors 'none'; base-uri 'self'; object-src 'none'; form-action 'self'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if p == "/metrics" || strings.HasPrefix(p, "/metrics/") || p == "/debug" || strings.HasPrefix(p, "/debug/") {
			http.NotFound(w, r)
			return
		}
		trailingSPA := p != "/" && !strings.HasPrefix(p, "/assets/") && strings.HasSuffix(p, "/") && !strings.HasSuffix(p, "//")
		name := strings.TrimPrefix(p, "/")
		if trailingSPA {
			name = strings.TrimSuffix(name, "/")
		}
		if name == "" {
			name = "index.html"
		}
		if !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		entry, e := fs.Stat(files, name)
		if trailingSPA || e != nil || !entry.Mode().IsRegular() {
			if strings.HasPrefix(name, "assets/") || strings.Contains(filepath.Base(name), ".") {
				http.NotFound(w, r)
				return
			}
			name = "index.html"
			if trailingSPA {
				// ServeFileFS would redirect a file request whose URL ends in '/'.
				// Preserve the SPA URL externally and normalize only the internal request.
				r = r.Clone(r.Context())
				r.URL.Path = strings.TrimSuffix(p, "/")
				r.URL.RawPath = ""
			}
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFileFS(w, r, files, name)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		// A rollback can serve older files (or files with an equal mtime) at
		// the same URL. Last-Modified alone incorrectly permits a 304 with
		// different bytes, leaving the browser's SW/script cache on a newer
		// release. Validate non-fingerprinted shell files by their content.
		// Preserve ServeFileFS's canonical index.html redirect.
		if strings.HasSuffix(r.URL.Path, "/index.html") {
			http.ServeFileFS(w, r, files, name)
			return
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(content)))
		// A zero modtime suppresses Last-Modified/IMS-only 304 responses.
		// A correct If-None-Match still permits normal 304 revalidation.
		http.ServeContent(w, r, filepath.Base(name), time.Time{}, bytes.NewReader(content))
	}), nil
}

// This probe targets only the loopback bind in its own App container, uses
// normal verification, and never contacts the externally configured origin.
func v2ReadyProbe() error {
	endpoint, err := url.Parse(os.Getenv("YLREADER_V2_READY_URL"))
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" ||
		endpoint.Path != "/readyz" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return errors.New("v2 probe requires a concrete loopback HTTPS ready endpoint")
	}
	ca, err := os.ReadFile(os.Getenv("YLREADER_V2_READY_CA"))
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return errors.New("v2 probe CA unavailable")
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(endpoint.String())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var report struct {
		Status string
		Checks map[string]string
	}
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2049))
	if resp.StatusCode != http.StatusOK || readErr != nil || len(raw) > 2048 || json.Unmarshal(raw, &report) != nil || report.Status != "ok" || len(report.Checks) != 4 ||
		report.Checks["postgres"] != "ok" || report.Checks["redis"] != "ok" || report.Checks["schema"] != "ok" || report.Checks["sandbox"] != "ok" {
		return errors.New("v2 readiness failed")
	}
	return nil
}
