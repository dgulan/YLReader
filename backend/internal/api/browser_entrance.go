package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const invalidBrowserOrigin = "invalid exact HTTPS origin"

// BrowserEntrance is configured per TLS listener, never selected by a request header.
type BrowserEntrance struct {
	origins map[string]string
	names   []string
	probe   string
}

func (e BrowserEntrance) CertificateNames() []string { return append([]string(nil), e.names...) }

func browserAuthority(raw string) (string, string, error) {
	bad := errors.New(invalidBrowserOrigin)
	if raw == "" || strings.ContainsAny(raw, "/\\?#@% \t\r\n\x00") {
		return "", "", bad
	}
	host, port := raw, ""
	brackets := strings.HasPrefix(raw, "[")
	if brackets && strings.HasSuffix(raw, "]") {
		host = raw[1 : len(raw)-1]
	} else if strings.Contains(raw, ":") {
		var err error
		host, port, err = net.SplitHostPort(raw)
		if err != nil || port == "" {
			return "", "", bad
		}
		v, err := strconv.Atoi(port)
		if err != nil || v < 1 || v > 65535 || strconv.Itoa(v) != port {
			return "", "", bad
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.String() != host || addr.Zone() != "" || brackets != addr.Is6() || addr.Is4In6() || addr.IsUnspecified() || addr.IsMulticast() {
			return "", "", bad
		}
	} else {
		if brackets || len(host) > 253 {
			return "", "", bad
		}
		// Refuse all-digit, hex-like or short-form IPv4 aliases instead of treating
		// them as DNS. DNS canonical names are ASCII; international names use A-labels.
		labels := strings.Split(host, ".")
		last := labels[len(labels)-1]
		numeric := last != ""
		for _, c := range last {
			numeric = numeric && c >= '0' && c <= '9'
		}
		if numeric || strings.HasPrefix(last, "0x") {
			return "", "", bad
		}
		for _, l := range labels {
			if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
				return "", "", bad
			}
			for _, c := range l {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return "", "", bad
				}
			}
		}
	}
	authority := host
	if brackets {
		authority = "[" + host + "]"
	}
	if port != "" && port != "443" {
		authority += ":" + port
	}
	return authority, host, nil
}
func browserOrigin(raw string) (string, string, error) {
	if !strings.HasPrefix(raw, "https://") {
		return "", "", errors.New(invalidBrowserOrigin)
	}
	return browserAuthority(strings.TrimPrefix(raw, "https://"))
}

// probe is only configured for the primary listener. Its authority is an
// in-container address, not an additional browser origin.
func NewBrowserEntrance(origins []string, probe string) (BrowserEntrance, error) {
	e := BrowserEntrance{origins: make(map[string]string)}
	if len(origins) < 1 || len(origins) > 8 {
		return e, errors.New("expected one to eight browser origins")
	}
	add := func(name string) {
		for _, v := range e.names {
			if v == name {
				return
			}
		}
		e.names = append(e.names, name)
	}
	for _, o := range origins {
		a, h, err := browserOrigin(o)
		if err != nil || e.origins[a] != "" {
			return e, errors.New("invalid or duplicate HTTPS browser origin")
		}
		e.origins[a] = "https://" + a
		add(h)
	}
	if probe != "" {
		a, h, err := browserAuthority(probe)
		if err != nil || h != "127.0.0.1" {
			return e, errors.New("invalid loopback probe authority")
		}
		e.probe = a
		add(h)
	}
	return e, nil
}

func (e BrowserEntrance) Overlaps(other BrowserEntrance) bool {
	for a := range e.origins {
		if other.origins[a] != "" {
			return true
		}
	}
	return false
}

type browserEntranceKey struct{}
type browserEntranceContext struct {
	auth         *BrowserAuth
	origin       string
	privateProbe bool
}

func browserPeer(addr string) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(addr)
	ip := ap.Addr().Unmap()
	return ip, err == nil && ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast()
}
func (e BrowserEntrance) authorize(r *http.Request) (string, bool) {
	if r.TLS == nil || r.URL.IsAbs() || r.URL.Host != "" {
		return "", false
	}
	a, _, err := browserAuthority(r.Host)
	if err != nil {
		return "", false
	}
	if e.probe != "" && a == e.probe && r.Method == http.MethodGet && r.URL.Path == "/readyz" && r.URL.RawQuery == "" {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		ip, valid := browserPeer(r.RemoteAddr)
		if ok && local.IP.Equal(net.IPv4(127, 0, 0, 1)) && valid && ip == netip.MustParseAddr("127.0.0.1") {
			return "https://" + a, true
		}
	}
	return e.origins[a], false
}
func (b *BrowserAuth) defaultEntrance(next http.Handler) http.Handler {
	return b.entrance(b.primary, next)
}
func (b *BrowserAuth) AtEntrance(e BrowserEntrance, next http.Handler) http.Handler {
	return b.entrance(e, next)
}
func (b *BrowserAuth) entrance(e BrowserEntrance, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if selected, _ := r.Context().Value(browserEntranceKey{}).(browserEntranceContext); selected.auth == b {
			next.ServeHTTP(w, r)
			return
		}
		o, p := e.authorize(r)
		if o == "" {
			securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "private, no-store")
				writeErrorCode(w, r, http.StatusForbidden, "forbidden")
			})).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), browserEntranceKey{}, browserEntranceContext{b, o, p})))
	})
}
func browserTarget(r *http.Request) browserEntranceContext {
	c, _ := r.Context().Value(browserEntranceKey{}).(browserEntranceContext)
	return c
}
func browserReferer(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return "", false
	}
	a, _, err := browserAuthority(u.Host)
	return "https://" + a, err == nil
}
