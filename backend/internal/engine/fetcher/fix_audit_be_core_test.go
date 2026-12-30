package fetcher

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/pkg/cache"
)

func TestFixAuditP1_2UTF8LateBody(t *testing.T) {
	body := strings.Repeat(" ", 1200) + "中文正文"
	resp, err := New(Config{}).decode(&http.Response{Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(body))}, "https://fixture.invalid")
	if err != nil || string(resp.Body) != body {
		t.Fatalf("late UTF8 corrupted: %q %v", string(resp.Body)[1200:], err)
	}
}
func TestFixAuditP1_3ReleasedLeaseMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { auditReleasedLease(t, NewMemoryAdmission()) })
}
func TestFixAuditP1_3ReleasedLeaseRedis(t *testing.T) {
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("isolated Valkey fixture required")
	}
	auditReleasedLease(t, cache.NewRedis(addr, time.Second))
}
func auditReleasedLease(t *testing.T, store combinedStore) {
	l := NewDomainLimiter(store)
	// This exercises the store's concurrency lease mode directly. A Legado
	// "1" now refills after 1 ms, before the delayed release below.
	ctx := context.WithValue(t.Context(), sourceContextKey{}, sourcePolicy{key: "yreader:test:source:" + uuid.NewString(), limit: 1})
	u, _ := url.Parse("https://one-" + uuid.NewString() + ".invalid/")
	v, _ := url.Parse("https://two-" + uuid.NewString() + ".invalid/")
	release, err := l.acquire(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	before := time.Now()
	r, e := l.acquire(ctx, v)
	if e != nil {
		t.Fatalf("released lease still denied after %v: %v", time.Since(before), e)
	}
	defer r()
	if elapsed := time.Since(before); elapsed > 500*time.Millisecond {
		t.Fatalf("released lease wait %v", elapsed)
	}
}
func TestFixAuditP2_1RedirectLimit(t *testing.T) {
	for _, limit := range []int{1, 5} {
		f := New(Config{MaxRedirects: limit})
		calls := 0
		f.client.Transport = auditTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			h := http.Header{}
			code := 200
			if calls <= limit {
				code = 302
				h.Set("Location", "/next")
			}
			return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
		})
		got, err := f.Get(t.Context(), "https://fixture.invalid", nil)
		if err != nil || got.StatusCode != 200 || calls != limit+1 {
			t.Fatalf("limit %d calls=%d err=%v", limit, calls, err)
		}
	}
}
func TestFixAuditP2_2RetryBodyRedirect(t *testing.T) {
	f := New(Config{Retries: 1, backoff: func(int) time.Duration { return 0 }})
	calls := 0
	f.client.Transport = auditTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if string(data) != "payload" {
			t.Fatalf("body lost %q", data)
		}
		if r.ContentLength != 7 || r.GetBody == nil && calls < 3 {
			t.Errorf("call %d replay metadata length=%d GetBody nil=%v", calls, r.ContentLength, r.GetBody == nil)
		}
		h := http.Header{}
		code := 200
		if calls == 1 {
			code = 503
		}
		if calls == 2 {
			code = 307
			h.Set("Location", "/final")
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	})
	resp, err := f.Fetch(t.Context(), "PUT", "https://fixture.invalid/start", nil, strings.NewReader("payload"))
	if err != nil || resp.StatusCode != 200 || calls != 3 {
		t.Fatalf("retry redirect failed calls=%d response=%v err=%v", calls, resp, err)
	}
}
func TestFixAuditP2_3TransportIdleBounds(t *testing.T) {
	tr := New(Config{}).client.Transport.(*http.Transport)
	if tr.MaxIdleConns <= 0 || tr.IdleConnTimeout <= 0 {
		t.Fatalf("unbounded idle sockets: %d %v", tr.MaxIdleConns, tr.IdleConnTimeout)
	}
	if tr.Proxy != nil || tr.DialContext == nil || tr.MaxResponseHeaderBytes != 64<<10 {
		t.Fatal("SSRF/header bound changed")
	}
}
