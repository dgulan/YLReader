package fetcher

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestR2BE09ResponseHeaderTimeout(t *testing.T) {
	done := make(chan struct{})
	var opened bool
	f := New(Config{ResponseHeaderTimeout: 20 * time.Millisecond, resolveFunc: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}, dialFunc: func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		opened = true
		go func() {
			defer close(done)
			defer b.Close()
			_, e := http.ReadRequest(bufio.NewReader(b))
			if e == nil {
				_, _ = io.Copy(io.Discard, b)
			}
		}()
		return a, nil
	}})
	_, e := f.Get(t.Context(), "http://fixture.invalid/", nil)
	if opened {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("synthetic transport leaked")
		}
	}
	if !errors.Is(e, context.DeadlineExceeded) || !errors.Is(e, ErrUpstreamError) {
		t.Errorf("response header timeout misclassified: %v", e)
	}
}
