package api

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"
)

// Fault injection, not an assertion about the frequency of dependency panics.
func TestAudit205ReadyRecovery(t *testing.T) {
	calls := 0
	s := NewServer(Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DBPing: func(context.Context) error {
		calls++
		if calls == 1 {
			panic("one injected probe failure")
		}
		return nil
	}})
	router := s.baseRouter()
	router.Get("/readyz", s.Readyz)
	get := func() int {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/readyz", nil).WithContext(ctx))
		return w.Code
	}
	if got := get(); got != 500 && got != 503 {
		t.Fatalf("unexpected first response %d", got)
	}
	// Skip any short-lived negative cache before each retry.
	now := time.Now()
	s.readyzNow = func() time.Time { return now }
	now = now.Add(2 * s.readyzTTL)
	first := get()
	now = now.Add(2 * s.readyzTTL)
	second := get()
	if first != 200 || second != 200 || calls != 3 || s.readyzWait != nil {
		t.Errorf("S1-01 retry HTTP %d, %d; total DBPing calls=%d, wait still set=%v", first, second, calls, s.readyzWait != nil)
	}
}
