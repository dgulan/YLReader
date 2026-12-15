package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrowserLoginRateDirectPeer(t *testing.T) {
	now := time.Unix(2000, 0)
	b := &BrowserAuth{origin: "https://fixture.invalid", host: "fixture.invalid", now: func() time.Time { return now }}
	h := b.Handler(http.NotFoundHandler())
	for i := 0; i < 8; i++ {
		if i == 7 {
			now = now.Add(6 * time.Second)
		}
		r := httptest.NewRequest("POST", "https://fixture.invalid/api/v1/auth/login", strings.NewReader("{"))
		r.RemoteAddr = "127.0.0.2:1111"
		r.Header.Set("X-Forwarded-For", "203.0.113.10")
		r.Header.Set("Origin", b.origin)
		r.Header.Set(browserCSRFHeader, "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 400
		if i >= 6 {
			want = 429
		}
		if i == 7 {
			want = 400
		}
		if w.Code != want {
			t.Fatalf("bounded login request %d: got %d want %d", i, w.Code, want)
		}
		if want == 429 && w.Header().Get("Retry-After") != "6" {
			t.Fatal("missing retry budget")
		}
	}
}
