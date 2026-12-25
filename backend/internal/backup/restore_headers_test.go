package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	headercrypto "yreader/backend/internal/pkg/crypto"
)

func headerRing(t *testing.T, kid string, value byte) *headercrypto.Keyring {
	t.Helper()
	ring, e := headercrypto.NewKeyring(kid, map[string][]byte{kid: bytes.Repeat([]byte{value}, 32)})
	if e != nil {
		t.Fatal(e)
	}
	return ring
}
func headerEnvelope(t *testing.T, ring *headercrypto.Keyring, user, source uuid.UUID, plain []byte) []byte {
	t.Helper()
	sealed, e := ring.Seal(plain, headercrypto.AAD(user, source))
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]string{"__enc": sealed})
	return raw
}

func TestRestoreHeaderAuthentication(t *testing.T) {
	user, source := uuid.New(), uuid.New()
	ring := headerRing(t, "primary", 1)
	raw := headerEnvelope(t, ring, user, source, []byte(`{"Cookie":"synthetic-secret-中文😀"}`))
	v, e := newHeaderVerifier([]string{"primary"}, ring)
	if e != nil {
		t.Fatal(e)
	}
	if e = v.check(user, source, raw); e != nil {
		t.Fatal(e)
	}
	if e = v.finish(); e != nil {
		t.Fatal(e)
	}
	for name, spec := range map[string]struct {
		ring         *headercrypto.Keyring
		user, source uuid.UUID
		raw          []byte
		expected     error
	}{
		"wrong-key":        {headerRing(t, "primary", 2), user, source, raw, ErrHeaderDecrypt},
		"wrong-user-aad":   {ring, uuid.New(), source, raw, ErrHeaderDecrypt},
		"wrong-source-aad": {ring, user, uuid.New(), raw, ErrHeaderDecrypt},
		"plaintext":        {ring, user, source, []byte(`{"Cookie":"synthetic-secret"}`), ErrHeaderEnvelope},
		"mixed-envelope":   {ring, user, source, bytes.Replace(raw, []byte(`{`), []byte(`{"extra":"secret",`), 1), ErrHeaderEnvelope},
		"malformed":        {ring, user, source, []byte(`{"__enc":"v1:primary:broken"}`), ErrHeaderDecrypt},
		"unknown-version":  {ring, user, source, bytes.Replace(raw, []byte("v1:"), []byte("v2:"), 1), ErrHeaderEnvelope},
		"invalid-plain":    {ring, user, source, headerEnvelope(t, ring, user, source, []byte(`[]`)), ErrHeaderEnvelope},
		"oversized-plain":  {ring, user, source, headerEnvelope(t, ring, user, source, []byte(`{"x":"`+strings.Repeat("x", 64<<10)+`"}`)), ErrHeaderEnvelope},
	} {
		t.Run(name, func(t *testing.T) {
			v, e := newHeaderVerifier([]string{"primary"}, spec.ring)
			if e != nil {
				t.Fatal(e)
			}
			e = v.check(spec.user, spec.source, spec.raw)
			if !errors.Is(e, spec.expected) || strings.Contains(e.Error(), "synthetic-secret") {
				t.Fatal("wrong or secret-bearing error", e)
			}
		})
	}
	if _, e = newHeaderVerifier([]string{"missing"}, ring); !errors.Is(e, ErrHeaderKey) {
		t.Fatal(e)
	}
	if _, e = newHeaderVerifier([]string{"primary"}, nil); !errors.Is(e, ErrHeaderKey) {
		t.Fatal(e)
	}
	empty, e := newHeaderVerifier(nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = empty.check(user, source, []byte(`{}`)); e != nil {
		t.Fatal(e)
	}
	if e = empty.finish(); e != nil {
		t.Fatal(e)
	}
	if e = empty.check(user, source, raw); !errors.Is(e, ErrHeaderInventory) {
		t.Fatal("undeclared key accepted", e)
	}
	unused, _ := newHeaderVerifier([]string{"primary"}, ring)
	if e = unused.finish(); !errors.Is(e, ErrHeaderInventory) {
		t.Fatal("unused declared key accepted", e)
	}
}

func TestRestoreHeaderUnicodeEscapes(t *testing.T) {
	for _, raw := range []string{`{"x":"\ud800"}`, `{"x":"\udc00"}`, `{"x":"\ud800x"}`, `{"x":1,"x":2}`} {
		if _, e := strictHeaderObject([]byte(raw), 128<<10); !errors.Is(e, ErrHeaderEnvelope) {
			t.Fatal("invalid object accepted")
		}
	}
	for _, raw := range []string{`{"x":"\ud83d\ude00"}`, `{"x":"\\ud800"}`, `{"x":"replacement �"}`} {
		if _, e := strictHeaderObject([]byte(raw), 128<<10); e != nil {
			t.Fatal("valid object rejected", e)
		}
	}
}
