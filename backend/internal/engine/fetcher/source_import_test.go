package fetcher

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

const sourceFixtureURL = "http://c-source-fixture.invalid"

func TestSourceImportBoundedHTTP(t *testing.T) {
	const contract = 32 << 20
	valid := `[{"bookSourceUrl":"https://c-source-fixture.invalid","bookSourceName":"Synthetic"}]`
	serve := func(w http.ResponseWriter, size int, zipped bool) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		var out io.Writer = w
		if zipped {
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			defer z.Close()
			out = z
		} else if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		io.WriteString(out, valid)
		pad := strings.Repeat(" ", 4096)
		for n := size - len(valid); n > 0; {
			part := min(n, len(pad))
			if _, err := io.WriteString(out, pad[:part]); err != nil {
				return
			}
			n -= part
		}
	}
	blocked := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/over":
			serve(w, contract+1, false)
		case "/legacy", "/redirected":
			serve(w, (17<<20)+33, false)
		case "/gzip":
			serve(w, contract, true)
		case "/oversize-gzip":
			serve(w, contract+1, true)
		case "/redirect":
			http.Redirect(w, req, "/redirected", http.StatusFound)
		case "/slow":
			w.(http.Flusher).Flush()
			close(blocked)
			<-req.Context().Done()
		default:
			serve(w, contract, false)
		}
	}))
	defer srv.Close()
	d := net.Dialer{}
	f := New(Config{
		resolveFunc: func(context.Context, string, string) ([]netip.Addr, error) {
			// Resolve only in the test's policy seam; never dial the placeholder IP.
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
		dialFunc: func(c context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(c, network, srv.Listener.Addr().String())
		},
	})
	if _, e := f.Get(t.Context(), sourceFixtureURL+"/legacy", nil); !errors.Is(e, ErrBodyTooLarge) || errors.Is(e, ErrSourceImportTooLarge) {
		t.Fatalf("ordinary 16 MiB boundary: %v", e)
	}
	imp := f.ForSourceImport()
	for _, tt := range []struct {
		path string
		size int
	}{
		{"/redirect", (17 << 20) + 33}, {"/exact", contract}, {"/gzip", contract}, {"/over", 0}, {"/oversize-gzip", 0},
	} {
		t.Run(tt.path, func(t *testing.T) {
			r, e := imp.Get(t.Context(), sourceFixtureURL+tt.path, nil)
			if tt.size == 0 {
				if !errors.Is(e, ErrBodyTooLarge) || !errors.Is(e, ErrSourceImportTooLarge) {
					t.Fatalf("expected size rejection: %v", e)
				}
			} else if e != nil || len(r.Body) != tt.size || !strings.HasPrefix(string(r.Body[:len(valid)]), valid) {
				t.Fatalf("remote import did not return %d UTF-8 bytes: %v", tt.size, e)
			}
		})
	}
	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		received := make(chan error, 1)
		go func() { _, e := imp.Get(ctx, sourceFixtureURL+"/slow", nil); received <- e }()
		select {
		case <-blocked:
			cancel()
		case <-ctx.Done():
			t.Fatal("no response from synthetic source")
		}
		select {
		case e := <-received:
			if !errors.Is(e, context.Canceled) {
				t.Fatalf("cancel not propagated: %v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("cancel did not unblock body")
		}
	})
}
