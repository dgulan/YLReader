//go:build linux

package storage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWave64CF0235PrivateFlatContract(t *testing.T) {
	for _, name := range []string{"Allowed", "Get", "CreateOnly", "CompareAndSwap", "NewTemp", "FlatTemp"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			files, root := secureFixture(t)
			if e := files.CreateOnly(ctx, "existing", strings.NewReader("old"), 3); e != nil {
				t.Fatal(e)
			}
			if name == "Allowed" {
				// Existing ordinary nested keys are unaffected.
				if e := files.CreateOnly(ctx, "ordinary/item", strings.NewReader("ok"), 2); e != nil || readBackup(t, files, "ordinary/item") != "ok" {
					t.Fatalf("ordinary nested key: %v", e)
				}
				if e := files.CompareAndSwap(ctx, "existing", digest("old"), []byte("new")); e != nil || readBackup(t, files, "existing") != "new" {
					t.Fatalf("valid CAS: %v", e)
				}
				return
			}
			if name == "FlatTemp" {
				tmp, e := files.NewTemp(ctx)
				if e != nil {
					t.Fatal(e)
				}
				defer func() {
					if e := tmp.Remove(); e != nil {
						t.Error(e)
					}
				}()
				if e = tmp.CreateOnly(ctx, "a-name", strings.NewReader("ok"), 2); e != nil || readBackup(t, tmp, "a-name") != "ok" {
					t.Fatalf("legal flat name: %v", e)
				}
				if e = tmp.CreateOnly(ctx, "nested/missing", strings.NewReader("x"), 1); !errors.Is(e, ErrInvalidKey) {
					t.Fatal("existing flat write changed")
				}
				r, e := tmp.Get(ctx, "nested/missing")
				if r != nil {
					r.Close()
				}
				if r != nil || !errors.Is(e, ErrInvalidKey) {
					t.Errorf("CF0235_FLAT: non-flat lookup must fail input validation, got %v", e)
				}
				return
			}

			// Add a special mode bit outside the private-directory contract.
			// Keep owner access and never grant any other access.
			if e := os.Chmod(root, os.ModeSticky|0700); e != nil {
				t.Fatal(e)
			}
			defer os.Chmod(root, 0700)
			info, statErr := os.Stat(root)
			if statErr != nil || info.Mode()&os.ModeSticky == 0 || info.Mode().Perm() != 0700 {
				t.Fatalf("fixture mode did not apply: %v", statErr)
			}
			var e error
			switch name {
			case "Get":
				var r io.ReadCloser
				r, e = files.Get(ctx, "missing")
				if r != nil {
					r.Close()
				}
			case "CreateOnly":
				e = files.CreateOnly(ctx, "existing", strings.NewReader("x"), 1)
			case "CompareAndSwap":
				e = files.CompareAndSwap(ctx, "existing", digest("stale"), []byte("new"))
			case "NewTemp":
				var tmp BackupTemp
				tmp, e = files.NewTemp(ctx)
				if tmp != nil {
					defer tmp.Remove()
				}
			}
			if !errors.Is(e, ErrUnsafeStorage) {
				t.Errorf("CF0235_PRIVATE: private contract must be checked before operation, got %v", e)
			}
			if b, e := os.ReadFile(filepath.Join(root, "existing")); e != nil || string(b) != "old" {
				t.Fatal("fixture unexpectedly changed")
			}
		})
	}
}
