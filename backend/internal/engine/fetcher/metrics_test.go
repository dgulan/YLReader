package fetcher

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetchCountsBlockedRequestsOnce(t *testing.T) {
	var reasons []string
	f := New(Config{
		OnBlockedRequest: func(reason string) { reasons = append(reasons, reason) },
		backoff:          func(int) time.Duration { return 0 },
	})
	var calls int
	var transportError error
	f.client.Transport = auditTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if transportError != nil {
			return nil, transportError
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
	})
	ctx := context.Background()
	const target = "https://fixture.invalid/"
	if resp, err := f.Get(ctx, target, nil); err != nil || string(resp.Body) != "ok" || len(reasons) != 0 {
		t.Fatalf("allowed control: response=%v error=%v events=%v", resp, err, reasons)
	}
	transportError = errors.Join(ErrSSRFBlocked, errors.New("permitted candidate failed"))
	if _, err := f.Get(ctx, target, nil); !errors.Is(err, ErrSSRFBlocked) || len(reasons) != 0 {
		t.Fatalf("mixed candidate control: error=%v events=%v", err, reasons)
	}
	transportError = errors.Join(
		&blockedRequestError{error: ErrSSRFBlocked, reason: "private"},
		&blockedRequestError{error: ErrSSRFBlocked, reason: "private"},
	)
	before := calls
	if _, err := f.Get(ctx, target, nil); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("blocked error = %v", err)
	}
	if calls != before+1 || len(reasons) != 1 || reasons[0] != "private" {
		t.Fatalf("blocked request used %d attempts and reported %v, want 1 attempt and [private]", calls-before, reasons)
	}
}

func TestAlreadyBlockedReasonLabels(t *testing.T) {
	for _, test := range []struct{ address, want string }{
		{"10.0.0.1", "private"},
		{"::1", "loopback"},
		{"::ffff:10.0.0.1", "mapped"},
		{"64:ff9b::a00:1", "nat64"},
		{"64:ff9b:1::a00:1", "nat64"},
		{"100.64.0.1", "other"},
	} {
		if got := ssrfBlockReason(netip.MustParseAddr(test.address)); got != test.want {
			t.Errorf("reason for %s = %q, want %q", test.address, got, test.want)
		}
	}
}

func TestResolvedDenialTelemetry(t *testing.T) {
	private := netip.MustParseAddr("10.0.0.1")
	for _, test := range []struct {
		name string
		ips  []netip.Addr
		want string
	}{
		{"same_reason", []netip.Addr{private, netip.MustParseAddr("10.0.0.2")}, "private"},
		{"mixed_reasons", []netip.Addr{private, netip.IPv6Loopback()}, "other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reasons []string
			var dials atomic.Int32
			f := New(Config{
				resolveFunc: func(context.Context, string, string) ([]netip.Addr, error) { return test.ips, nil },
				dialFunc: func(context.Context, string, string) (net.Conn, error) {
					dials.Add(1)
					return nil, errors.New("unexpected fixture dial")
				},
				OnBlockedRequest: func(reason string) { reasons = append(reasons, reason) },
			})
			_, err := f.Get(context.Background(), "http://fixture.invalid/", nil)
			if !errors.Is(err, ErrSSRFBlocked) || dials.Load() != 0 || len(reasons) != 1 || reasons[0] != test.want {
				t.Fatalf("error=%v dials=%d events=%v, want policy rejection, no dial and [%s]", err, dials.Load(), reasons, test.want)
			}
		})
	}
}
