package backup

import "testing"

func TestAppRestoreOnlineURL(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{"absolute_http", "http://synthetic.test/book", true},
		{"absolute_https", "https://synthetic.test/novel?q=one", true},
		{"trimmed_legacy", " https://synthetic.test/chapter ", true},
		{"empty", "", false},
		{"blank", "  ", false},
		{"missing_host", "https:///chapter", false},
		{"relative", "/chapter", false},
		{"local_reference", "local:book:0", false},
		{"bad_escape", "https://synthetic.test/%", false},
		{"valid_port", "https://synthetic.test:8443/book", true},
		{"port_zero", "https://synthetic.test:0/book", false},
		{"port_overflow", "https://synthetic.test:65536/book", false},
		{"empty_port", "https://synthetic.test:/book", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := appRestoreOnlineURL(tc.raw); got != tc.want {
				t.Fatalf("valid = %t, want %t", got, tc.want)
			}
		})
	}
}
