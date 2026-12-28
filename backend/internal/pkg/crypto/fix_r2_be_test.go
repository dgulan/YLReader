package crypto

import (
	"strings"
	"testing"
)

func TestR2BE11KID(t *testing.T) {
	for _, kid := range []string{"x space", "中", "a/b", strings.Repeat("x", 65)} {
		if _, e := NewKeyring(kid, map[string][]byte{kid: make([]byte, KeySize)}); e == nil {
			t.Errorf("invalid kid accepted %q", kid)
		}
	}
	for _, kid := range []string{"a_A-1", strings.Repeat("x", 64)} {
		if _, e := NewKeyring(kid, map[string][]byte{kid: make([]byte, KeySize)}); e != nil {
			t.Errorf("valid kid rejected: %v", e)
		}
	}
}
