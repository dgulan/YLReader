package api

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"
)

func TestExactEntranceAuthorities(t *testing.T) {
	for _, v := range []string{"http://127.0.0.1", "null", "https://127.1", "https://0177.0.0.1", "https://127.0.0.1:0", "https://a.test:65536", "https://a.test:0443", "https://a.test/", "https://a.test?", "https://a.test#", "https://u@a.test", "https://*.test", "https://a.test.", "https://[::ffff:7f00:1]", "https://0x7f000001", "https://a.test,other.test"} {
		if _, err := NewBrowserEntrance([]string{v}, ""); err == nil {
			t.Errorf("noncanonical test authority accepted: %s", v)
		}
	}
	if _, err := NewBrowserEntrance([]string{"https://a.test", "https://a.test:443"}, ""); err == nil {
		t.Fatal("default-port duplicate")
	}
	if _, err := NewBrowserEntrance([]string{"https://[::1]:8443", "https://a.test:18443"}, "127.0.0.1:8443"); err != nil {
		t.Fatal(err)
	}
}
func TestEntranceScopeAndWriteOrigin(t *testing.T) {
	primary, err := NewBrowserEntrance([]string{"https://a.test", "https://b.test:18443"}, "127.0.0.1:8443")
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewBrowserEntrance([]string{"https://c.test:8444"}, "")
	if err != nil {
		t.Fatal(err)
	}
	auth := &BrowserAuth{primary: primary}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if browserUnsafe(r.Method) && !auth.sameOriginWrite(r) {
			w.WriteHeader(403)
			return
		}
		if browserTarget(r).privateProbe {
			w.WriteHeader(202)
			return
		}
		w.WriteHeader(204)
	})
	cases := []struct {
		e                          BrowserEntrance
		method, path, host, origin string
		local, remote              net.IP
		want                       int
	}{
		{primary, "GET", "/sw.js", "unconfigured.test", "", nil, nil, 403},
		{primary, "GET", "/", "a.test:443", "", nil, nil, 204},
		{primary, "POST", "/api/v1/auth/login", "a.test", "https://a.test:443", nil, nil, 204},
		{primary, "POST", "/api/v1/auth/login", "a.test", "https://b.test:18443", nil, nil, 403},
		{primary, "POST", "/api/v1/auth/login", "b.test:18443", "https://a.test", nil, nil, 403},
		{primary, "POST", "/api/v1/auth/login", "b.test:18443", "null", nil, nil, 403},
		{primary, "POST", "/api/v1/auth/login", "b.test:18443", "", nil, nil, 403},
		{other, "GET", "/", "a.test", "", nil, nil, 403},
		{other, "GET", "/", "c.test:8444", "", nil, nil, 204},
		{primary, "GET", "/readyz", "127.0.0.1:8443", "", net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 1), 202},
		{primary, "GET", "/readyz", "127.0.0.1:8443", "", net.IPv4(10, 8, 1, 2), net.IPv4(127, 0, 0, 1), 403},
		{primary, "GET", "/readyz", "127.0.0.1:8443", "", net.IPv4(127, 0, 0, 1), net.IPv4(10, 8, 1, 2), 403},
	}
	for i, c := range cases {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Host = c.host
		r.TLS = &tls.ConnectionState{}
		if c.local != nil {
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: c.local, Port: 8443}))
			r.RemoteAddr = net.JoinHostPort(c.remote.String(), "6542")
		}
		r.Header.Set("X-Forwarded-Host", "a.test")
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		r.Header.Set(browserCSRFHeader, "1")
		w := httptest.NewRecorder()
		auth.AtEntrance(c.e, next).ServeHTTP(w, r)
		if w.Code != c.want {
			t.Fatalf("case %d got %d want %d", i, w.Code, c.want)
		}
	}
}
func TestBoundedLoginBudget(t *testing.T) {
	at := time.Unix(4000, 0)
	var ip browserLoginRate
	for n := 0; n < browserLoginEntries; n++ {
		name := netip.AddrFrom4([4]byte{192, 0, byte(n >> 8), byte(n)}).String() + ":8080"
		if !ip.allow(at, name) {
			t.Fatal("fixture admission unexpectedly denied")
		}
	}
	if !ip.allow(at, "198.51.100.23:8080") || !ip.allow(at, "198.51.100.24:8080") || ip.allow(at, "198.51.100.25:8080") || len(ip.buckets) != browserLoginEntries {
		t.Fatal("overflow must remain bounded and shared")
	}
	for n := 0; n < 5; n++ {
		if !ip.allow(at, "[::ffff:192.0.0.1]:9090") {
			t.Fatal("fixed tracked budget lost")
		}
	}
	if ip.allow(at, "192.0.0.1:8080") {
		t.Fatal("mapped IPv4 received second budget")
	}
	if !ip.allow(at.Add(11*time.Minute), "198.51.100.25:8080") {
		t.Fatal("inactive peer keys not retired")
	}
	var g browserLoginBudget
	for n := 0; n < 5; n++ {
		if !g.account(at, "same normalized account") {
			t.Fatal("known account credit lost")
		}
	}
	for n := 0; n < browserLoginEntries-1; n++ {
		if !g.account(at, "fixture-"+strconv.Itoa(n)) {
			t.Fatal("account fixture admission")
		}
	}
	if g.account(at.Add(4*time.Second), "same normalized account") || !g.account(at.Add(12*time.Second), "same normalized account") {
		t.Fatal("account refill must not be reset by denial")
	}
	if !g.account(at, "secondary one") || !g.account(at, "secondary two") || g.account(at, "secondary three") || len(g.accounts) != browserLoginEntries {
		t.Fatal("shared overflow or retained account budget broken")
	}
	releases := []func(){}
	for n := 0; n < 4; n++ {
		f, ok := g.enter(at)
		if !ok {
			t.Fatal("endpoint capacity")
		}
		releases = append(releases, f)
	}
	if _, ok := g.enter(at); ok {
		t.Fatal("inflight bound bypassed")
	}
	for _, f := range releases {
		f()
	}
	for n := 0; n < 8; n++ {
		f, ok := g.enter(at)
		if !ok {
			t.Fatal("global rate budget too low")
		}
		f()
	}
	if _, ok := g.enter(at); ok {
		t.Fatal("global rate budget not shared")
	}
	if f, ok := g.enter(at.Add(time.Second)); ok {
		f()
	} else {
		t.Fatal("global credit did not recover")
	}
}
