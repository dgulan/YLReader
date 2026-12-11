//go:build linux

package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type wave63ChildWriter interface {
	CreateOnly(context.Context, string, io.Reader, int64) error
	Get(context.Context, string) (io.ReadCloser, error)
}

func TestWave63CF0236DirectorySync(t *testing.T) {
	ctx := t.Context()
	const operation = "ca5f7352-c1c2-41af-88de-cf0236000001"
	const payload = "synthetic-wave63"
	type childOpener func(*testing.T, *backupLocal, string) (wave63ChildWriter, string)
	newTemp := func(t *testing.T, parent *backupLocal, root string) (wave63ChildWriter, string) {
		t.Helper()
		child, err := parent.NewTemp(ctx)
		if err != nil {
			t.Fatalf("setup NewTemp: %v", err)
		}
		t.Cleanup(func() {
			if err := child.Remove(); err != nil {
				if retained, ok := child.(RetainedBackupTemp); ok {
					if closeErr := retained.Retain(); closeErr != nil {
						t.Errorf("retain after blocked cleanup: %v", closeErr)
					}
				}
				t.Errorf("cleanup NewTemp: %v", err)
			}
		})
		return child, filepath.Join(root, child.Reference())
	}
	openDir := func(t *testing.T, parent *backupLocal, root string) (wave63ChildWriter, string) {
		t.Helper()
		child, err := parent.OpenDirectory(ctx, "child", true)
		if err != nil {
			t.Fatalf("setup OpenDirectory: %v", err)
		}
		t.Cleanup(func() {
			if err := child.Close(); err != nil {
				t.Errorf("cleanup OpenDirectory: %v", err)
			}
		})
		return child, filepath.Join(root, "child")
	}
	publication := func(t *testing.T, parent *backupLocal, root string) (wave63ChildWriter, string) {
		t.Helper()
		child, err := parent.NewPublication(ctx, operation)
		if err != nil {
			t.Fatalf("setup NewPublication: %v", err)
		}
		t.Cleanup(func() {
			if err := child.Close(); err != nil {
				t.Errorf("cleanup NewPublication: %v", err)
			}
		})
		return child, filepath.Join(root, ".publish-"+strings.ReplaceAll(operation, "-", ""))
	}

	run := func(t *testing.T, open childOpener, mode string) {
		t.Helper()
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatalf("setup root mode: %v", err)
		}
		files, err := OpenBackupFiles(root)
		if err != nil {
			t.Fatalf("setup OpenBackupFiles: %v", err)
		}
		t.Cleanup(func() {
			if err := files.Close(); err != nil {
				t.Errorf("cleanup root: %v", err)
			}
		})
		parent := files.(*backupLocal)
		var target unix.Stat_t
		var childSyncs, initSyncs, otherSyncs int
		armed := false
		if mode != "DefaultFSync" {
			parent.syncDirectory = func(fd int) error {
				var actual unix.Stat_t
				if err := unix.Fstat(fd, &actual); err != nil {
					t.Errorf("hook fstat: %v", err)
					return err
				}
				if !armed {
					initSyncs++
					return unix.Fsync(fd)
				}
				if actual.Dev != target.Dev || actual.Ino != target.Ino {
					otherSyncs++
					return unix.Fsync(fd)
				}
				childSyncs++
				if mode == "HookFailure" {
					return unix.EIO
				}
				return unix.Fsync(fd)
			}
		}

		child, path := open(t, parent, root)
		if err := unix.Stat(path, &target); err != nil || target.Mode&unix.S_IFMT != unix.S_IFDIR {
			t.Fatalf("setup child identity: %v", err)
		}
		armed = true // Do not count or fault the constructor's parent directory sync.
		const key = "marker.txt"
		err = child.CreateOnly(ctx, key, strings.NewReader(payload), int64(len(payload)))
		t.Logf("CHILD_OBSERVATION mode=%s dev=%d ino=%d init_syncs=%d child_syncs=%d other_syncs=%d create_err=%v",
			mode, target.Dev, target.Ino, initSyncs, childSyncs, otherSyncs, err)
		switch mode {
		case "HookFailure":
			if childSyncs == 0 || !errors.Is(err, ErrCommitUnknown) {
				t.Errorf("CF0236_CHILD_SYNC: child hook calls=%d, CreateOnly err=%v; want child hook invoked and ErrCommitUnknown", childSyncs, err)
			}
		case "HookSuccess":
			if childSyncs == 0 || err != nil {
				t.Errorf("CF0236_CHILD_SYNC: child hook calls=%d, CreateOnly err=%v; want child hook invoked and success", childSyncs, err)
			}
		case "DefaultFSync":
			if err != nil {
				t.Errorf("default sync publication: %v", err)
			}
		}

		// CreateOnly renames before directory sync. An uncertain result must not
		// imply rollback or invite overwriting the visible marker.
		reader, err := child.Get(ctx, key)
		if err != nil {
			t.Fatalf("read back marker: %v", err)
		}
		got, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || string(got) != payload {
			t.Fatalf("marker readback = %q, read err=%v, close err=%v", got, readErr, closeErr)
		}
		if err := child.CreateOnly(ctx, key, strings.NewReader("x"), 1); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate CreateOnly = %v, want ErrConflict", err)
		}
	}

	for _, entry := range []struct {
		name string
		open childOpener
	}{
		{"NewTemp", newTemp},
		{"OpenDirectory", openDir},
		{"PublicationControl", publication},
	} {
		t.Run(entry.name, func(t *testing.T) {
			for _, mode := range []string{"DefaultFSync", "HookSuccess", "HookFailure"} {
				t.Run(mode, func(t *testing.T) { run(t, entry.open, mode) })
			}
		})
	}
}
