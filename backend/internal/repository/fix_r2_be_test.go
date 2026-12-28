package repository

import (
	"errors"
	"testing"
)

func TestR2BE10HeaderUnicode(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`{"x":"\uD800"}`), []byte(`{"\uDC00":"x"}`), []byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}} {
		_, e := sealSourceHeaderValue(&BookSource{Header: raw})
		if !errors.Is(e, ErrInvalidArgument) {
			t.Errorf("malformed Unicode accepted %q: %v", raw, e)
		}
	}
	for _, raw := range []string{`{"x":"\uD83D\uDE00"}`, `{"x":"\\uD800"}`, `{"x":"😀"}`} {
		if _, e := sealSourceHeaderValue(&BookSource{Header: []byte(raw)}); e != nil {
			t.Errorf("valid Unicode rejected %q: %v", raw, e)
		}
	}
}
