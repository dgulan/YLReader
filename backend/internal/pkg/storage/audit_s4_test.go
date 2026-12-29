package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditS4DeletePrefixRejectsSymlinksAndDanglingLinks(t *testing.T) {
	rootDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "precious.txt")
	if err := os.WriteFile(outsideFile, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}

	fs, err := NewLocalFS(rootDir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rejects directory symlink pointing outside root", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(rootDir, "local"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(rootDir, "local", "escaped")
		if err := os.Symlink(outsideDir, link); err != nil {
			t.Fatal(err)
		}
		err := fs.DeletePrefix(context.Background(), "local/escaped/")
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink rejection error, got %v", err)
		}
		if data, rerr := os.ReadFile(outsideFile); rerr != nil || string(data) != "keep-me" {
			t.Fatalf("outside file must remain intact: data=%q err=%v", string(data), rerr)
		}
	})

	t.Run("rejects dangling symlink instead of false success", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(rootDir, "local"), 0o755); err != nil {
			t.Fatal(err)
		}
		dangling := filepath.Join(rootDir, "local", "dangling")
		if err := os.Symlink(filepath.Join(outsideDir, "does-not-exist"), dangling); err != nil {
			t.Fatal(err)
		}
		err := fs.DeletePrefix(context.Background(), "local/dangling/")
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected error on dangling symlink, got %v", err)
		}
	})

	t.Run("rejects nested child symlink inside prefix", func(t *testing.T) {
		nestedDir := filepath.Join(rootDir, "local", "book-nested")
		if err := os.MkdirAll(nestedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, filepath.Join(nestedDir, "0.txt")); err != nil {
			t.Fatal(err)
		}
		err := fs.DeletePrefix(context.Background(), "local/book-nested/")
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink rejection for child symlink, got %v", err)
		}
		if _, statErr := os.Stat(outsideFile); statErr != nil {
			t.Fatalf("outside file must remain intact: %v", statErr)
		}
	})

	t.Run("deletes normal prefix tree and ignores missing prefix", func(t *testing.T) {
		if err := fs.Put(context.Background(), "local/clean-book/0.txt", strings.NewReader("chapter0"), 8); err != nil {
			t.Fatal(err)
		}
		if err := fs.DeletePrefix(context.Background(), "local/clean-book/"); err != nil {
			t.Fatalf("normal DeletePrefix failed: %v", err)
		}
		if err := fs.DeletePrefix(context.Background(), "local/clean-book/"); err != nil {
			t.Fatalf("idempotent missing DeletePrefix failed: %v", err)
		}
	})
}
