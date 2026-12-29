package backup

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestAppArchiveStreamEndAndIdentity(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "key")
	if e := os.WriteFile(path, bytes.Repeat([]byte{7}, 32), 0600); e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	k, e := v2AEAD(ctx, path)
	if e != nil {
		t.Fatal(e)
	}
	plain := bytes.Repeat([]byte("known record data\n"), (3*appBlock)/18)
	makeStream := func() []byte {
		t.Helper()
		var b bytes.Buffer
		w, e := newAppWriter(ctx, &b, k, 8*appBlock)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write(plain); e != nil {
			t.Fatal(e)
		}
		if e = w.finish(); e != nil {
			t.Fatal(e)
		}
		return b.Bytes()
	}
	a, b := makeStream(), makeStream()
	read := func(raw []byte, n int64) ([]byte, error) {
		r, e := newAppReader(ctx, bytes.NewReader(raw), k, n)
		if e != nil {
			return nil, e
		}
		return io.ReadAll(r)
	}
	if p, e := read(a, 8*appBlock); e != nil || !bytes.Equal(p, plain) {
		t.Fatalf("round trip: %v", e)
	}
	start := len(appDomain) + 32
	span := 4 + appBlock + k.Overhead()
	altered := append([]byte(nil), a...)
	altered[start+100] ^= 1
	makeOther := func(p ...[]byte) []byte {
		var d []byte
		for _, x := range p {
			d = append(d, x...)
		}
		return d
	}
	checks := map[string][]byte{
		"authenticated data changed": altered,
		"missing final byte":         a[:len(a)-1],
		"trailing byte":              append(append([]byte(nil), a...), 0),
		"foreign stream":             makeOther(a[:start+span], b[start+span:]),
		"duplicate unit":             makeOther(a[:start+span], a[start:start+span], a[start+span:]),
		"reordered unit":             makeOther(a[:start], a[start+span:start+2*span], a[start:start+span], a[start+2*span:]),
		"missing unit":               makeOther(a[:start], a[start+span:]),
	}
	for n, raw := range checks {
		t.Run(n, func(t *testing.T) {
			if _, e := read(raw, 8*appBlock); e == nil {
				t.Fatal("incomplete or unauthenticated stream accepted")
			}
		})
	}
	if _, e := read(a, appBlock); e == nil {
		t.Fatal("bounded reader accepted more than the ceiling")
	}
}

func TestAppArchiveRequiresRaw32ByteKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.key")
	for _, size := range []int{31, 32, 33, 44, 64} {
		if err := os.WriteFile(path, bytes.Repeat([]byte{'x'}, size), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := v2AEAD(t.Context(), path)
		if (err == nil) != (size == 32) {
			t.Fatalf("unexpected key acceptance for %d bytes: %v", size, err)
		}
	}
}
