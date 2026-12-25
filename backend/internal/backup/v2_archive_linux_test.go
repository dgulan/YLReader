package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestV2ArchiveAuthenticationAndInventory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, wrong, path := filepath.Join(dir, "a.key"), filepath.Join(dir, "wrong.key"), filepath.Join(dir, "d.v2")
	for p, v := range map[string]byte{key: 1, wrong: 2} {
		if err := os.WriteFile(p, bytes.Repeat([]byte{v}, 32), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := &v2Payload{meta: v2Manifest{Family: "ylreader-v2", Version: 1, Instance: "12ce50f3-c9e0-4bde-8e67-056cc56cf384", Ledger: strings.Repeat("c", 64), Catalog: strings.Repeat("d", 64), Sequences: map[string]int64{}, Excluded: map[string]int64{}}, data: map[string][]byte{}}
	for _, seq := range v2Sequences {
		p.meta.Sequences[seq] = 1
	}
	for _, name := range v2Excluded {
		p.meta.Excluded[name] = 0
	}
	for _, table := range v2Tables {
		if err := p.install("db/"+table.name, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.write(ctx, path, key); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := V2Inspect(ctx, path, key); err != nil || got.ArchiveSHA256 != v2Hash(good) {
		t.Fatalf("readback error: %v", err)
	}
	if _, err := p.write(ctx, path, key); err == nil {
		t.Fatal("replaced an existing archive")
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, good) {
		t.Fatal("existing archive changed")
	}
	if _, err := V2Inspect(ctx, path, wrong); !errors.Is(err, ErrV2Auth) {
		t.Fatalf("wrong key: %v", err)
	}
	altered := append([]byte(nil), good...)
	altered[len(altered)-1] ^= 1
	badpath := filepath.Join(dir, "altered.v2")
	if err := os.WriteFile(badpath, altered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := V2Inspect(ctx, badpath, key); !errors.Is(err, ErrV2Auth) {
		t.Fatalf("modified data: %v", err)
	}
	auth, err := v2AEAD(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"wrong-version", "path", "duplicate", "digest", "trailing"} {
		t.Run(kind, func(t *testing.T) {
			m := p.meta
			m.Entries = append([]v2Entry(nil), m.Entries...)
			switch kind {
			case "wrong-version":
				m.Version++
			case "path":
				m.Entries[0].Name = "objects/../unlisted.txt"
			case "duplicate":
				m.Entries = append(m.Entries, m.Entries[0])
				sort.Slice(m.Entries, func(i, j int) bool { return m.Entries[i].Name < m.Entries[j].Name })
			case "digest":
				m.Entries[0].SHA = strings.Repeat("f", 64)
			}
			var data bytes.Buffer
			w := tar.NewWriter(&data)
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			if err = v2TarWrite(w, "manifest.json", b); err != nil {
				t.Fatal(err)
			}
			for _, a := range m.Entries {
				if err = v2TarWrite(w, a.Name, p.data[a.Name]); err != nil {
					t.Fatal(err)
				}
			}
			if err = w.Close(); err != nil {
				t.Fatal(err)
			}
			if kind == "trailing" {
				data.WriteByte(0)
			}
			a := auth.Seal([]byte(v2ArchiveDomain), nil, data.Bytes(), []byte(v2ArchiveDomain))
			dest := filepath.Join(dir, kind+".v2")
			if err = os.WriteFile(dest, a, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err = V2Inspect(ctx, dest, key); !errors.Is(err, ErrV2Format) {
				t.Fatalf("expected format rejection, got %v", err)
			}
		})
	}
}
