//go:build linux

package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type wave64CancelOnCheck struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *wave64CancelOnCheck) Err() error {
	c.checks++
	if c.checks == 4 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestWave64CF0243SecretInputAndCancellation(t *testing.T) {
	for _, name := range []string{"ValidBounds", "NoncanonicalDot", "NoncanonicalSeparator", "NoncanonicalTrailing", "InvalidFirst", "PreCanceled", "Expired", "Cooperative"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			legal := filepath.Join(root, "normal-file.txt")
			const size = 64 << 10
			if e := os.WriteFile(legal, make([]byte, size), 0600); e != nil {
				t.Fatal(e)
			}
			ctx := t.Context()
			noData := func(ctx context.Context, path string, max int64, want error, tag string) {
				t.Helper()
				b, e := ReadBackupSecret(ctx, path, max)
				if b != nil || !errors.Is(e, want) {
					t.Errorf("%s: result length=%d, err=%v, want %v", tag, len(b), e, want)
				}
			}
			switch name {
			case "ValidBounds":
				b, e := ReadBackupSecret(ctx, legal, size)
				if e != nil || len(b) != size {
					t.Fatal("legal input did not read full length")
				}
				noData(ctx, legal, size-1, ErrUnsafeStorage, "size boundary")
				noData(ctx, legal, 0, ErrInvalidKey, "lower call bound")
				noData(ctx, legal, 1<<20+1, ErrInvalidKey, "upper call bound")
			case "NoncanonicalDot":
				noData(ctx, root+"/./missing", size, ErrInvalidKey, "CF0243_RAW")
			case "NoncanonicalSeparator":
				noData(ctx, root+"//missing", size, ErrInvalidKey, "CF0243_RAW")
			case "NoncanonicalTrailing":
				noData(ctx, root+"/missing/", size, ErrInvalidKey, "CF0243_RAW")
			case "InvalidFirst":
				c, cancel := context.WithCancel(ctx)
				cancel()
				noData(c, filepath.Join(root, ".invalid"), size, ErrInvalidKey, "CF0243_PRECEDENCE")
			case "PreCanceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				noData(c, legal, size, context.Canceled, "pre-cancel")
			case "Expired":
				c, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				noData(c, legal, size, context.DeadlineExceeded, "deadline")
			case "Cooperative":
				c, cancel := context.WithCancel(ctx)
				defer cancel()
				controlled := &wave64CancelOnCheck{Context: c, cancel: cancel}
				// The sufficiently large regular fixture forces multiple reads. The
				// context signals cancellation at a cooperative checkpoint.
				noData(controlled, legal, size, context.Canceled, "cooperative cancel")
				if c.Err() != context.Canceled {
					t.Fatal("fixture did not cancel")
				}
			}
		})
	}
}
