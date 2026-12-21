package fetcher

import (
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

type metadataOrigin struct {
	scheme string
	host   string
	port   uint16
}

// normalizedMetadataOrigin is an authorization predicate, not a URL routing
// or SSRF policy. Invalid or ambiguous authorities grant no metadata access.
func normalizedMetadataOrigin(u *url.URL) (metadataOrigin, bool) {
	if u == nil || u.Opaque != "" || u.User != nil || u.Host == "" || strings.HasSuffix(u.Host, ":") {
		return metadataOrigin{}, false
	}
	out := metadataOrigin{scheme: strings.ToLower(u.Scheme)}
	switch out.scheme {
	case "http":
		out.port = 80
	case "https":
		out.port = 443
	default:
		return metadataOrigin{}, false
	}
	host := u.Hostname()
	if host == "" || strings.ContainsAny(host, "%/\\@\x00\r\n\t ") {
		return metadataOrigin{}, false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is6() != strings.HasPrefix(u.Host, "[") || ip.Zone() != "" {
			return metadataOrigin{}, false
		}
		out.host = ip.String()
	} else {
		if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
			return metadataOrigin{}, false
		}
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || ascii == "" {
			return metadataOrigin{}, false
		}
		out.host = strings.ToLower(ascii)
	}
	if raw := u.Port(); raw != "" {
		for i := range raw {
			if raw[i] < '0' || raw[i] > '9' {
				return metadataOrigin{}, false
			}
		}
		port, err := strconv.ParseUint(raw, 10, 16)
		if err != nil || port == 0 {
			return metadataOrigin{}, false
		}
		out.port = uint16(port)
	} else if u.Host != host && u.Host != "["+host+"]" {
		return metadataOrigin{}, false
	}
	return out, true
}

func sameMetadataOrigin(a, b *url.URL) bool {
	x, okX := normalizedMetadataOrigin(a)
	y, okY := normalizedMetadataOrigin(b)
	return okX && okY && x == y
}

// SameMetadataOrigin reports whether the two absolute web URLs authorize the
// same request metadata. It must not be used to authorize an outbound dial.
func SameMetadataOrigin(a, b string) bool {
	x, errX := url.Parse(strings.TrimSpace(a))
	y, errY := url.Parse(strings.TrimSpace(b))
	return errX == nil && errY == nil && sameMetadataOrigin(x, y)
}

// redirectMetadataAllowed keeps an entire redirect chain inside the initial
// trust boundary. net/http can copy the initial headers again on later hops.
func redirectMetadataAllowed(target *url.URL, via []*http.Request) bool {
	for _, hop := range via {
		if hop == nil || !sameMetadataOrigin(hop.URL, target) {
			return false
		}
	}
	return true
}

// RemoveUnscopedMetadata removes metadata that is only authorized for the
// source origin. Delete the map key as supplied even for non-canonical input.
func RemoveUnscopedMetadata(h http.Header) {
	for name := range h {
		k := strings.ToLower(name)
		switch k {
		case "authorization", "proxy-authorization", "cookie", "cookie2", "referer", "origin":
			delete(h, name)
		default:
			if strings.HasPrefix(k, "x-") || strings.Contains(k, "auth") ||
				strings.Contains(k, "token") || strings.Contains(k, "secret") ||
				strings.Contains(k, "session") || strings.Contains(k, "cookie") ||
				strings.Contains(k, "key") {
				delete(h, name)
			}
		}
	}
}
