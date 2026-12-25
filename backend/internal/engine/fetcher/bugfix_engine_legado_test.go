package fetcher

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestBatch4YLB029RedirectUnsafe(t *testing.T) {
	for _, target := range []string{"file:///synthetic", "ftp://example.com/a", "http://user:pw@example.com/a", "https://example.com:65536/a"} {
		t.Run(target, func(t *testing.T) {
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Location", target)
				w.WriteHeader(302)
			}))
			defer server.Close()
			_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
			f := newLoopbackFetcher()
			_, e := f.Get(t.Context(), "http://fixture.invalid:"+port+"/", nil)
			if !errors.Is(e, ErrUnsafeURL) || hits.Load() != 1 {
				t.Fatal(e, hits.Load())
			}
		})
	}
	// Validate every hop's shape before transport or metadata handling.
	f := New(Config{})
	for _, raw := range []string{"ftp://example.com", "https://user:pw@example.com", "https://example.com:65536"} {
		u, _ := url.Parse(raw)
		if e := f.checkRedirect(&http.Request{URL: u}, nil); !errors.Is(e, ErrUnsafeURL) {
			t.Error(raw, e)
		}
	}
}
func TestBatch4YLB029MixedDNSError(t *testing.T) {
	var dials, blocked atomic.Int32
	transient := errors.New("synthetic dial failure")
	f := New(Config{
		resolveFunc: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("8.8.8.8")}, nil
		},
		dialFunc: func(_ context.Context, _, addr string) (net.Conn, error) {
			dials.Add(1)
			if addr != "8.8.8.8:443" {
				t.Error("unsafe dial", addr)
			}
			return nil, transient
		},
		OnBlockedRequest: func(string) { blocked.Add(1) }, backoff: func(int) time.Duration { return 0 },
	})
	_, e := f.Get(t.Context(), "https://synthetic.invalid/", nil)
	if !errors.Is(e, transient) || errors.Is(e, ErrSSRFBlocked) || dials.Load() != int32(f.cfg.Retries+1) || blocked.Load() != 0 {
		t.Fatal(e, dials.Load(), blocked.Load())
	}
}
