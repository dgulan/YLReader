//go:build linux

package storage

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestR2BE12ParentSync(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires nonroot for directory open permission refusal")
	}
	p := t.TempDir()
	fs, e := NewLocalFS(p)
	if e != nil {
		t.Fatal(e)
	}
	// Owner write/search but not read: rename succeeds, directory open needed
	// for durability fails. Published content remains available with unknown durability.
	if e = os.Chmod(p, 0300); e != nil {
		t.Fatal(e)
	}
	defer os.Chmod(p, 0700)
	e = fs.Put(t.Context(), "book", strings.NewReader("payload"), 7)
	if !errors.Is(e, ErrCommitUnknown) {
		t.Errorf("directory sync failure not surfaced: %v", e)
	}
	b, re := os.ReadFile(p + "/book")
	if re != nil || string(b) != "payload" {
		t.Errorf("post-rename bytes: %q %v", b, re)
	}
}
