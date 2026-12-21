package fetcher

import (
	"net/http"
	"net/url"
	"testing"
)

func TestMetadataOriginContract(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		allowed    bool
	}{
		{"same", "https://BOOK.invalid/book", "https://book.invalid/next", true},
		{"defaultTLS", "https://book.invalid:443/", "https://book.invalid/", true},
		{"defaultHTTP", "http://book.invalid/", "http://book.invalid:80/", true},
		{"samePrivatePort", "https://book.invalid:8443/", "https://book.invalid:8443/book", true},
		{"differentPort", "https://book.invalid:8443/", "https://book.invalid:9443/", false},
		{"differentHost", "https://book.invalid/", "https://other.invalid/", false},
		{"upgradeIsDistinct", "http://book.invalid/", "https://book.invalid/", false},
		{"downgradeIsDistinct", "https://book.invalid/", "http://book.invalid/", false},
		{"relativeInvalid", "/book", "/book", false},
		{"emptyPortInvalid", "https://book.invalid:/", "https://book.invalid/", false},
		{"unknownScheme", "ftp://book.invalid/", "ftp://book.invalid/", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if SameMetadataOrigin(c.a, c.b) != c.allowed {
				t.Fatal("unexpected metadata decision")
			}
		})
	}
}

func TestMetadataWithdrawnAcrossRedirectHistory(t *testing.T) {
	source, _ := url.Parse("https://book.invalid/")
	same, _ := url.Parse("https://book.invalid:443/item")
	other, _ := url.Parse("https://other.invalid/item")
	if !redirectMetadataAllowed(same, []*http.Request{{URL: source}}) ||
		redirectMetadataAllowed(same, []*http.Request{{URL: source}, {URL: other}, {URL: same}}) ||
		redirectMetadataAllowed(same, []*http.Request{nil}) {
		t.Fatal("redirect history did not retain the original trust boundary")
	}
}

func TestUnscopedMetadataFilter(t *testing.T) {
	h := http.Header{"origin": {"synthetic"}, "referer": {"synthetic"}, "X-Example": {"synthetic"}, "Accept": {"text/plain"}}
	RemoveUnscopedMetadata(h)
	if len(h) != 1 || h.Get("Accept") != "text/plain" {
		t.Fatal("ordinary Accept should be the only retained field")
	}
}
