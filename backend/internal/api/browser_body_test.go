package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBrowserBodyBoundsOnRealTransport(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]string
		if err := decodeBrowserBodyWithin(w, r, &v, 175*time.Millisecond, "username"); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	s := httptest.NewTLSServer(h)
	defer s.Close()
	c := s.Client()
	c.Timeout = 2 * time.Second
	for _, tc := range []struct {
		label, body string
		code        int
	}{
		{"short bounded JSON", `{"username":"fixture"}`, 204},
		{"oversized JSON", `{"username":"` + strings.Repeat("x", 9000) + `"}`, 400},
		{"invalid trailing JSON", `{"username":"fixture"} {}`, 400},
	} {
		r, err := c.Post(s.URL, "application/json", strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(tc.label, err)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode != tc.code {
			t.Errorf("%s: status %d", tc.label, r.StatusCode)
		}
	}
	// A deliberately incomplete, benign synthetic request must not hold a
	// reader after the route deadline, and another normal request still works.
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan struct{})
	go func() { defer close(done); _, _ = w.Write([]byte(`{"username":`)) }()
	defer func() { r.Close(); <-done }()
	start := time.Now()
	rr, err := c.Post(s.URL, "application/json", r)
	if err != nil {
		t.Fatal(err)
	}
	rr.Body.Close()
	if rr.StatusCode != 400 || time.Since(start) > time.Second {
		t.Fatal("incomplete body outlived bounded reader")
	}
	rr, err = c.Post(s.URL, "application/json", strings.NewReader(`{"username":"fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	rr.Body.Close()
	if rr.StatusCode != 204 {
		t.Fatal("later valid request refused")
	}
}
