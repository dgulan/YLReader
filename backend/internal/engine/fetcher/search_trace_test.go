package fetcher

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type searchTraceTransport func(*http.Request) (*http.Response, error)

func (f searchTraceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSearchRetryContract(t *testing.T) {
	for _, a := range []struct {
		name, method             string
		codes                    []int
		wireErr                  error
		wantStatus, wantAttempts int
		last                     string
	}{
		{"normal", "GET", []int{200}, nil, 200, 1, "ok"},
		{"empty-body", "GET", []int{200}, nil, 200, 1, "ok"},
		{"persistent", "GET", []int{503, 503, 503}, nil, 0, 3, "http_503"},
		{"recover-second", "GET", []int{503, 200}, nil, 200, 2, "ok"},
		{"recover-third", "GET", []int{503, 503, 200}, nil, 200, 3, "ok"},
		{"429-with-retry-after", "GET", []int{429, 200}, nil, 429, 1, "http_429"},
		{"other-5xx", "GET", []int{502, 200}, nil, 200, 2, "ok"},
		{"fixed-post", "POST", []int{200}, nil, 200, 1, "ok"},
		{"fixed-post-no-retry", "POST", []int{503, 200}, nil, 0, 1, "http_503"},
		{"policy", "GET", nil, ErrSSRFBlocked, 0, 1, "policy_denied"},
		{"timeout", "GET", nil, context.DeadlineExceeded, 0, 1, "timeout"},
		{"connect", "GET", nil, &net.OpError{Op: "dial", Err: errors.New("fixture failure")}, 0, 3, "fetch_error"},
	} {
		t.Run(a.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := New(Config{})
				f.cfg.backoff = func(n int) time.Duration {
					if n == 1 {
						return 200 * time.Millisecond
					}
					return 600 * time.Millisecond
				}
				calls := 0
				f.client.Transport = searchTraceTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					if a.wireErr != nil {
						return nil, a.wireErr
					}
					if r.Method != a.method {
						t.Fatal(r.Method)
					}
					body := "fixture"
					if a.name == "empty-body" {
						body = ""
					}
					if r.Method == "POST" {
						v, e := io.ReadAll(r.Body)
						if e != nil || string(v) != "term=fixture" {
							t.Fatal("POST body changed")
						}
					}
					return &http.Response{StatusCode: a.codes[calls-1], Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Retry-After": {"7"}}}, nil
				})
				var attempts []SearchFetchAttempt
				ctx := WithSearchDiagnostics(t.Context(), func(x SearchFetchAttempt) { attempts = append(attempts, x) })
				var body io.Reader
				if a.method == "POST" {
					body = strings.NewReader("term=fixture")
				}
				res, err := f.Fetch(ctx, a.method, "https://fixture.invalid/search", nil, body)
				if !((a.wantStatus == 0 && err != nil) || (a.wantStatus != 0 && err == nil && res.StatusCode == a.wantStatus)) {
					t.Fatalf("response=%v error=%v", res, err)
				}
				if calls != a.wantAttempts || len(attempts) != calls || attempts[len(attempts)-1].Outcome != a.last {
					t.Fatalf("count=%d attempts=%+v", calls, attempts)
				}
				if len(attempts) == 3 && a.name == "recover-third" && attempts[1].BackoffUS+attempts[2].BackoffUS != 800000 {
					t.Fatalf("third attempt budget changed: %+v", attempts)
				}
				if a.name == "empty-body" && len(res.Body) != 0 {
					t.Fatal("legal empty was not empty")
				}
			})
		})
	}
	t.Run("cancel during backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := New(Config{})
			f.cfg.backoff = func(int) time.Duration { return time.Second }
			var got []SearchFetchAttempt
			first := make(chan struct{})
			f.client.Transport = searchTraceTransport(func(r *http.Request) (*http.Response, error) {
				if len(got) != 0 {
					t.Fatal("request started after cancel")
				}
				close(first)
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("fixture"))}, nil
			})
			done := make(chan error, 1)
			go func() {
				_, e := f.Get(WithSearchDiagnostics(ctx, func(x SearchFetchAttempt) { got = append(got, x) }), "https://fixture.invalid/", nil)
				done <- e
			}()
			<-first
			synctest.Wait()
			cancel()
			if !errors.Is(<-done, context.Canceled) || len(got) != 2 || got[1].Started || got[1].Outcome != "canceled" {
				t.Fatalf("%+v", got)
			}
		})
	})
}
