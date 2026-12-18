package fetcher

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http/httptrace"
	"net/netip"
	"sync"
	"time"
)

type searchPolicyKey struct{}
type searchTimingKey struct{}
type searchReporter func(SearchFetchAttempt)

// SearchFetchAttempt contains only measurements and coded outcome, never request data.
// Network timings may be zero for pool reuse, immediate errors, or an unobserved phase.
type SearchFetchAttempt struct {
	Number                                               int    `json:"number"`
	Started                                              bool   `json:"started"`
	Status                                               int    `json:"status,omitempty"`
	Outcome                                              string `json:"outcome"`
	TotalUS, BackoffUS, DNSUS, ConnectUS, TTFBUS, BodyUS int64
	DNSCount, ConnectCount, TTFBCount                    int
	Reused                                               bool
}

// WithSearchDiagnostics collects only timing and sanitized outcomes for one search probe.
func WithSearchDiagnostics(ctx context.Context, report func(SearchFetchAttempt)) context.Context {
	return context.WithValue(ctx, searchPolicyKey{}, searchReporter(report))
}

type attemptTiming struct {
	mu           sync.Mutex
	data         SearchFetchAttempt
	start, write time.Time
	closed       bool
}

func (a *attemptTiming) update(f func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		f()
	}
}

func (a *attemptTiming) attach(ctx context.Context) context.Context {
	return context.WithValue(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(i httptrace.GotConnInfo) { a.update(func() { a.data.Reused = a.data.Reused || i.Reused }) },
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			a.update(func() {
				if i.Err == nil {
					a.write = time.Now()
				}
			})
		},
		GotFirstResponseByte: func() {
			a.update(func() {
				if !a.write.IsZero() {
					a.data.TTFBUS += time.Since(a.write).Microseconds()
					a.data.TTFBCount++
					a.write = time.Time{}
				}
			})
		},
	}), searchTimingKey{}, a)
}

func (a *attemptTiming) finish(err error) SearchFetchAttempt {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closed = true
	a.data.TotalUS = time.Since(a.start).Microseconds()
	a.data.Outcome = SearchOutcomeCode(a.data.Status, err)
	return a.data // no callback or destination escapes
}

func readSearchResponse(ctx context.Context, r io.Reader, limit int64, probe bool) ([]byte, error) {
	a, _ := ctx.Value(searchTimingKey{}).(*attemptTiming)
	if a == nil {
		return readBudgetedResponse(ctx, r, limit, probe)
	}
	start := time.Now()
	value, err := readBudgetedResponse(ctx, r, limit, probe)
	a.update(func() { a.data.BodyUS += time.Since(start).Microseconds() })
	return value, err
}

// SearchOutcomeCode is a diagnostic taxonomy, not a public response mapping.
func SearchOutcomeCode(status int, err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrSSRFBlocked), errors.Is(err, ErrUnsafeURL), errors.Is(err, ErrRedirectTooMany), errors.Is(err, ErrBodyTooLarge), errors.Is(err, ErrResponseBudget), errors.Is(err, ErrChallengeRequired):
		return "policy_denied"
	case errors.Is(err, ErrRateLimit):
		return "domain_limited"
	case status == 429:
		return "http_429"
	case status == 503:
		return "http_503"
	case status >= 500:
		return "http_other_5xx"
	case status >= 400:
		return "http_other_4xx"
	}
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return "timeout"
		}
		return "fetch_error"
	}
	return "ok"
}

func measuredResolve(ctx context.Context, resolve func(context.Context, string, string) ([]netip.Addr, error), host string) ([]netip.Addr, error) {
	a, _ := ctx.Value(searchTimingKey{}).(*attemptTiming)
	if a == nil {
		return resolve(ctx, "ip", host)
	}
	start := time.Now()
	v, err := resolve(ctx, "ip", host)
	a.update(func() { a.data.DNSUS += time.Since(start).Microseconds(); a.data.DNSCount++ })
	return v, err
}
func measuredDial(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), network, addr string) (net.Conn, error) {
	a, _ := ctx.Value(searchTimingKey{}).(*attemptTiming)
	if a == nil {
		return dial(ctx, network, addr)
	}
	start := time.Now()
	v, err := dial(ctx, network, addr)
	a.update(func() { a.data.ConnectUS += time.Since(start).Microseconds(); a.data.ConnectCount++ })
	return v, err
}
