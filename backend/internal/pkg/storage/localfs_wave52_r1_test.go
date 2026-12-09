package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func assertInsideRoot(t *testing.T, root, target string) {
	t.Helper()
	rel, err := filepath.Rel(root, target)
	if err != nil {
		t.Fatalf("filepath.Rel(%q, %q): %v", root, target, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		t.Fatalf("STOP_BOUNDARY: target %q escaped root %q (rel=%q)", target, root, rel)
	}
}

func listRootEntries(t *testing.T, root string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		entries = append(entries, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk root %q: %v", root, err)
	}
	return entries
}

func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	for _, rel := range listRootEntries(t, root) {
		if strings.HasPrefix(filepath.Base(rel), ".yreader-put-") {
			t.Fatalf("leftover temporary put file found: %s", rel)
		}
	}
}

func readBackObject(t *testing.T, fs *LocalFS, key string) string {
	t.Helper()
	rc, err := fs.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll(%q): %v", key, err)
	}
	return string(data)
}

type countingRepeatReader struct {
	remaining int64
	chunkSize int
	bytesRead atomic.Int64
	readCalls atomic.Int64
}

func (r *countingRepeatReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if r.chunkSize > 0 && n > r.chunkSize {
		n = r.chunkSize
	}
	if int64(n) > r.remaining {
		n = int(r.remaining)
	}
	for i := 0; i < n; i++ {
		p[i] = 'A'
	}
	r.remaining -= int64(n)
	r.bytesRead.Add(int64(n))
	r.readCalls.Add(1)
	if r.remaining == 0 {
		return n, io.EOF
	}
	return n, nil
}

type cooperativeCancelReader struct {
	totalChunks int
	chunkSize   int
	cancelAfter int
	cancel      context.CancelFunc
	chunksRead  atomic.Int64
}

func (r *cooperativeCancelReader) Read(p []byte) (int, error) {
	idx := int(r.chunksRead.Load())
	if idx >= r.totalChunks {
		return 0, io.EOF
	}
	n := r.chunkSize
	if n > len(p) {
		n = len(p)
	}
	for i := 0; i < n; i++ {
		p[i] = 'B'
	}
	after := int(r.chunksRead.Add(1))
	if after == r.cancelAfter && r.cancel != nil {
		r.cancel()
	}
	if after >= r.totalChunks {
		return n, io.EOF
	}
	return n, nil
}

type cancelOnFinalEOFReader struct {
	data   []byte
	offset int
	cancel context.CancelFunc
}

func (r *cancelOnFinalEOFReader) Read(p []byte) (int, error) {
	if r.offset >= len(r.data) {
		if r.cancel != nil {
			r.cancel()
		}
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	if r.offset >= len(r.data) {
		if r.cancel != nil {
			r.cancel()
		}
		return n, io.EOF
	}
	return n, nil
}

// TestWave52R1_CF0239_WindowsKeyBaselineAndLegalRegression verifies the approved,
// strictly root-contained Windows normal object key scope, existing key-rejection
// baseline, and root-contained Windows NTFS baseline observations for EDGE-077 / CF-0239.
// It constructs NO out-of-bounds targets and touches NO real paths.
func TestWave52R1_CF0239_WindowsKeyBaselineAndLegalRegression(t *testing.T) {
	t.Run("legal_keys_put_get_exists_delete_and_deleteprefix", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx := context.Background()
		bookPrefix := "local/11111111-2222-3333-4444-555555555555/"
		legalObjects := []struct {
			key     string
			content string
		}{
			{bookPrefix + "0.txt", "chapter-0-content"},
			{bookPrefix + "1.txt", "chapter-1-content"},
			{bookPrefix + "cover.jpg", "synthetic-cover-bytes"},
			{"a..b.txt", "double-dot-filename"},
			{"books/nested/ch-001.txt", "nested-chapter"},
			{"unicode/章节一.txt", "中文正文内容"},
		}
		for _, obj := range legalObjects {
			resolved, perr := fs.path(obj.key)
			if perr != nil {
				t.Fatalf("path(%q): %v", obj.key, perr)
			}
			assertInsideRoot(t, fs.Root(), resolved)
			if err := fs.Put(ctx, obj.key, strings.NewReader(obj.content), int64(len(obj.content))); err != nil {
				t.Fatalf("Put(%q): %v", obj.key, err)
			}
			ok, err := fs.Exists(ctx, obj.key)
			if err != nil || !ok {
				t.Fatalf("Exists(%q) = (%v, %v), want (true, nil)", obj.key, ok, err)
			}
			if got := readBackObject(t, fs, obj.key); got != obj.content {
				t.Fatalf("Get(%q) = %q, want %q", obj.key, got, obj.content)
			}
		}
		assertNoTempFiles(t, fs.Root())

		// DeletePrefix removes the book directory tree without disturbing unrelated keys.
		if err := fs.DeletePrefix(ctx, bookPrefix); err != nil {
			t.Fatalf("DeletePrefix(%q): %v", bookPrefix, err)
		}
		for _, k := range []string{bookPrefix + "0.txt", bookPrefix + "1.txt", bookPrefix + "cover.jpg"} {
			if ok, err := fs.Exists(ctx, k); err != nil || ok {
				t.Fatalf("Exists(%q) after DeletePrefix = (%v, %v), want (false, nil)", k, ok, err)
			}
		}
		if got := readBackObject(t, fs, "a..b.txt"); got != "double-dot-filename" {
			t.Fatalf("unrelated key damaged: got %q", got)
		}

		// Clean remaining synthetic objects and confirm empty root.
		if err := fs.DeletePrefix(ctx, "local/"); err != nil {
			t.Fatalf("DeletePrefix(local/): %v", err)
		}
		if err := fs.Delete(ctx, "a..b.txt"); err != nil {
			t.Fatalf("Delete(a..b.txt): %v", err)
		}
		if err := fs.DeletePrefix(ctx, "books/"); err != nil {
			t.Fatalf("DeletePrefix(books/): %v", err)
		}
		if err := fs.DeletePrefix(ctx, "unicode/"); err != nil {
			t.Fatalf("DeletePrefix(unicode/): %v", err)
		}
		if entries := listRootEntries(t, fs.Root()); len(entries) != 0 {
			t.Fatalf("root not empty after cleanup: %v", entries)
		}
		t.Logf("CF0239_LEGAL_REGRESSION_OK goos=%s legal_objects=%d leftover_entries=0", runtime.GOOS, len(legalObjects))
	})

	t.Run("existing_invalid_keys_rejected_without_creating_objects", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx := context.Background()
		invalidKeys := []string{
			"",
			".",
			"a\x00b",
			"/abs/path",
			`\abs\path`,
			"../escape.txt",
			"../../etc/passwd",
		}
		for _, k := range invalidKeys {
			if err := fs.Put(ctx, k, strings.NewReader("x"), 1); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("Put(%q) err = %v, want ErrInvalidKey", k, err)
			}
			if _, err := fs.Get(ctx, k); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("Get(%q) err = %v, want ErrInvalidKey", k, err)
			}
			if err := fs.Delete(ctx, k); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("Delete(%q) err = %v, want ErrInvalidKey", k, err)
			}
		}
		for _, pfx := range []string{"", ".", "../", "/abs/"} {
			if err := fs.DeletePrefix(ctx, pfx); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("DeletePrefix(%q) err = %v, want ErrInvalidKey", pfx, err)
			}
		}
		if entries := listRootEntries(t, fs.Root()); len(entries) != 0 {
			t.Fatalf("invalid keys created entries in root: %v", entries)
		}
		t.Logf("CF0239_EXISTING_INVALID_REJECTED_OK count=%d leftover_entries=0", len(invalidKeys))
	})

	t.Run("baseline_root_contained_windows_ntfs_key_observations", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows NTFS baseline observation only applies on windows")
		}
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx := context.Background()

		// 1) Strictly root-contained relative backslash key
		bsKey := `local/winobs/sub\leaf.txt`
		bsResolved, err := fs.path(bsKey)
		if err != nil {
			t.Logf("CF0239_OBS_BACKSLASH validateKey_rejected=%v", err)
		} else {
			assertInsideRoot(t, fs.Root(), bsResolved)
			if err := fs.Put(ctx, bsKey, strings.NewReader("bs-payload"), 10); err != nil {
				t.Fatalf("Put(%q): %v", bsKey, err)
			}
			gotSlash := readBackObject(t, fs, "local/winobs/sub/leaf.txt")
			t.Logf("CF0239_OBS_BACKSLASH accepted=true root_contained=true slash_readback=%q", gotSlash)
		}

		// 2) Strictly root-contained case-folding observation
		if err := fs.Put(ctx, "local/winobs/case.txt", strings.NewReader("lower"), 5); err != nil {
			t.Fatalf("Put(case.txt): %v", err)
		}
		if err := fs.Put(ctx, "local/winobs/CASE.TXT", strings.NewReader("UPPER"), 5); err != nil {
			t.Fatalf("Put(CASE.TXT): %v", err)
		}
		gotCase := readBackObject(t, fs, "local/winobs/case.txt")
		t.Logf("CF0239_OBS_CASE_FOLD root_contained=true case_txt_after_UPPER=%q overwritten=%v", gotCase, gotCase == "UPPER")

		// 3) Strictly root-contained trailing-dot observation
		if err := fs.Put(ctx, "local/winobs/trail.txt", strings.NewReader("base"), 4); err != nil {
			t.Fatalf("Put(trail.txt): %v", err)
		}
		if err := fs.Put(ctx, "local/winobs/trail.txt.", strings.NewReader("DOT!"), 4); err != nil {
			t.Fatalf("Put(trail.txt.): %v", err)
		}
		gotTrail := readBackObject(t, fs, "local/winobs/trail.txt")
		t.Logf("CF0239_OBS_TRAILING_DOT root_contained=true trail_txt_after_dot=%q overwritten=%v", gotTrail, gotTrail == "DOT!")

		if err := fs.DeletePrefix(ctx, "local/winobs/"); err != nil {
			t.Fatalf("DeletePrefix(local/winobs/): %v", err)
		}
		if err := fs.DeletePrefix(ctx, "local/"); err != nil {
			t.Fatalf("DeletePrefix(local/): %v", err)
		}
		if entries := listRootEntries(t, fs.Root()); len(entries) != 0 {
			t.Fatalf("root not empty after baseline observation cleanup: %v", entries)
		}
		t.Logf("CF0239_BASELINE_OBSERVATIONS_CLEAN root_contained=true leftover_entries=0 cf0239_fix_authorized=false")
	})
}

func TestWave52R1_CF0240_PutNormalAndSizeContract(t *testing.T) {
	t.Run("normal_exact_size_and_readback", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		payload := "wave-52-r1-exact-payload"
		if err := fs.Put(context.Background(), "books/b1/ch0.txt", strings.NewReader(payload), int64(len(payload))); err != nil {
			t.Fatalf("Put exact: %v", err)
		}
		if got := readBackObject(t, fs, "books/b1/ch0.txt"); got != payload {
			t.Fatalf("readback = %q, want %q", got, payload)
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("zero_size_empty_file_succeeds", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		if err := fs.Put(context.Background(), "books/b1/empty.txt", bytes.NewReader(nil), 0); err != nil {
			t.Fatalf("Put zero size empty: %v", err)
		}
		if got := readBackObject(t, fs, "books/b1/empty.txt"); got != "" {
			t.Fatalf("readback = %q, want empty", got)
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("zero_size_rejects_nonempty_stream_bounded", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b1/zero-keep.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("old-zero"), 8); err != nil {
			t.Fatalf("seed Put: %v", err)
		}
		r := &countingRepeatReader{remaining: 64 * 1024, chunkSize: 1024}
		err = fs.Put(context.Background(), key, r, 0)
		if err == nil {
			t.Fatalf("Put(size=0, 64KiB reader) succeeded, want error")
		}
		if gotRead := r.bytesRead.Load(); gotRead > 1 {
			t.Fatalf("Put(size=0) read %d bytes from oversized stream, want <= 1 byte", gotRead)
		}
		if got := readBackObject(t, fs, key); got != "old-zero" {
			t.Fatalf("existing target overwritten: got %q, want %q", got, "old-zero")
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("negative_size_unknown_length_allowed", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		payload := "unknown-size-stream-content"
		if err := fs.Put(context.Background(), "books/b1/neg.txt", strings.NewReader(payload), -1); err != nil {
			t.Fatalf("Put(size=-1): %v", err)
		}
		if got := readBackObject(t, fs, "books/b1/neg.txt"); got != payload {
			t.Fatalf("readback = %q, want %q", got, payload)
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("short_read_under_declared_size_fails_and_preserves_target", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b1/short.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("keep-short"), 10); err != nil {
			t.Fatalf("seed Put: %v", err)
		}
		if err := fs.Put(context.Background(), key, strings.NewReader("tiny"), 10); err == nil {
			t.Fatalf("Put short stream succeeded, want size mismatch error")
		}
		if got := readBackObject(t, fs, key); got != "keep-short" {
			t.Fatalf("existing target damaged: got %q, want %q", got, "keep-short")
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("oversize_stream_bounded_read_and_write_no_publish", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b1/oversize.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("existing-target-content"), 23); err != nil {
			t.Fatalf("seed Put: %v", err)
		}
		const declaredSize int64 = 1024
		r := &countingRepeatReader{remaining: 256 * 1024, chunkSize: 1024}
		err = fs.Put(context.Background(), key, r, declaredSize)
		if err == nil {
			t.Fatalf("Put oversized stream succeeded, want error")
		}
		if gotRead := r.bytesRead.Load(); gotRead > declaredSize+1 {
			t.Fatalf("Put oversized stream read %d bytes (declared=%d), want bounded <= %d", gotRead, declaredSize, declaredSize+1)
		}
		if got := readBackObject(t, fs, key); got != "existing-target-content" {
			t.Fatalf("existing target overwritten: got %q, want %q", got, "existing-target-content")
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("max_int64_size_no_overflow_and_preserves_target", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b1/maxint64.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("keep-max"), 8); err != nil {
			t.Fatalf("seed Put: %v", err)
		}
		err = fs.Put(context.Background(), key, strings.NewReader("four"), math.MaxInt64)
		if err == nil {
			t.Fatalf("Put(size=MaxInt64, 4 bytes) succeeded, want mismatch error")
		}
		if got := readBackObject(t, fs, key); got != "keep-max" {
			t.Fatalf("existing target damaged: got %q, want %q", got, "keep-max")
		}
		assertNoTempFiles(t, fs.Root())
	})
}

func TestWave52R1_CF0240_PutCancelMidWrite(t *testing.T) {
	t.Run("cancel_mid_write_preserves_existing_target_and_cleans_temp", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b2/ch0.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("original-before-cancel"), 22); err != nil {
			t.Fatalf("seed Put: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := &cooperativeCancelReader{
			totalChunks: 8,
			chunkSize:   4096,
			cancelAfter: 1,
			cancel:      cancel,
		}
		err = fs.Put(ctx, key, r, int64(r.totalChunks*r.chunkSize))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Put mid-write cancel err = %v, want errors.Is(context.Canceled)", err)
		}
		if chunks := r.chunksRead.Load(); chunks >= int64(r.totalChunks) {
			t.Fatalf("Put did not abort mid-write: read %d/%d chunks", chunks, r.totalChunks)
		}
		if got := readBackObject(t, fs, key); got != "original-before-cancel" {
			t.Fatalf("existing target overwritten on cancel: got %q", got)
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("cancel_mid_write_new_key_not_published_and_cleans_temp", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := &cooperativeCancelReader{
			totalChunks: 8,
			chunkSize:   4096,
			cancelAfter: 1,
			cancel:      cancel,
		}
		key := "books/b2/new-canceled.txt"
		err = fs.Put(ctx, key, r, int64(r.totalChunks*r.chunkSize))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Put mid-write cancel (new key) err = %v, want errors.Is(context.Canceled)", err)
		}
		if ok, eerr := fs.Exists(context.Background(), key); eerr != nil || ok {
			t.Fatalf("Exists(%q) after cancel = (%v, %v), want (false, nil)", key, ok, eerr)
		}
		assertNoTempFiles(t, fs.Root())
	})
}

func TestWave52R1_CF0240_PutCancelBeforeRenamePublish(t *testing.T) {
	t.Run("cancel_after_eof_before_rename_aborts_publish_and_preserves_target", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		key := "books/b3/ch0.txt"
		if err := fs.Put(context.Background(), key, strings.NewReader("pre-rename-original"), 19); err != nil {
			t.Fatalf("seed Put: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		payload := []byte("should-not-be-published")
		r := &cancelOnFinalEOFReader{
			data:   payload,
			cancel: cancel,
		}
		err = fs.Put(ctx, key, r, int64(len(payload)))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Put cancel-before-rename err = %v, want errors.Is(context.Canceled)", err)
		}
		if got := readBackObject(t, fs, key); got != "pre-rename-original" {
			t.Fatalf("existing target overwritten despite pre-rename cancel: got %q", got)
		}
		assertNoTempFiles(t, fs.Root())
	})

	t.Run("post_publish_cancel_does_not_falsely_report_uncommitted", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		key := "books/b3/committed.txt"
		if err := fs.Put(ctx, key, strings.NewReader("committed-ok"), 12); err != nil {
			t.Fatalf("Put with active ctx failed: %v", err)
		}
		cancel()
		if got := readBackObject(t, fs, key); got != "committed-ok" {
			t.Fatalf("committed object readback = %q, want committed-ok", got)
		}
		assertNoTempFiles(t, fs.Root())
	})
}

func TestWave52R1_CF0240_DeletePrefixBehaviorAndErrorPropagation(t *testing.T) {
	t.Run("normal_delete_prefix_removes_target_and_preserves_sibling", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx := context.Background()
		if err := fs.Put(ctx, "local/book-del/sub/a.txt", strings.NewReader("aaa"), 3); err != nil {
			t.Fatalf("seed a.txt: %v", err)
		}
		if err := fs.Put(ctx, "local/book-del/b.txt", strings.NewReader("bbb"), 3); err != nil {
			t.Fatalf("seed b.txt: %v", err)
		}
		if err := fs.Put(ctx, "local/book-keep/c.txt", strings.NewReader("ccc"), 3); err != nil {
			t.Fatalf("seed c.txt: %v", err)
		}
		if err := fs.DeletePrefix(ctx, "local/book-del/"); err != nil {
			t.Fatalf("DeletePrefix(local/book-del/): %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(fs.Root(), "local", "book-del")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected local/book-del removed, statErr = %v", statErr)
		}
		if got := readBackObject(t, fs, "local/book-keep/c.txt"); got != "ccc" {
			t.Fatalf("sibling book damaged: got %q, want ccc", got)
		}
	})

	t.Run("nonexistent_prefix_is_idempotent", func(t *testing.T) {
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		if err := fs.DeletePrefix(context.Background(), "local/does-not-exist/"); err != nil {
			t.Fatalf("DeletePrefix(nonexistent) err = %v, want nil", err)
		}
	})

	t.Run("real_dir_remove_failure_propagates_error", func(t *testing.T) {
		if runtime.GOOS != "windows" {
			t.Skip("Windows directory handle lock mechanism applies on windows")
		}
		root := t.TempDir()
		fs, err := NewLocalFS(root)
		if err != nil {
			t.Fatalf("NewLocalFS: %v", err)
		}
		ctx := context.Background()
		if err := fs.Put(ctx, "local/book-lock/sub/f.txt", strings.NewReader("file"), 4); err != nil {
			t.Fatalf("seed locked dir file: %v", err)
		}
		if err := fs.Put(ctx, "local/book-sibling/keep.txt", strings.NewReader("stay"), 4); err != nil {
			t.Fatalf("seed sibling: %v", err)
		}

		subDir := filepath.Join(fs.Root(), "local", "book-lock", "sub")
		assertInsideRoot(t, fs.Root(), subDir)
		// Open a directory handle on Windows without FILE_SHARE_DELETE:
		// WalkDir can traverse and unlink f.txt, while os.Remove(subDir) fails with a real OS sharing error.
		dirHandle, err := os.Open(subDir)
		if err != nil {
			t.Fatalf("open subDir lock handle: %v", err)
		}
		defer dirHandle.Close()

		derr := fs.DeletePrefix(ctx, "local/book-lock/")
		if derr == nil {
			t.Fatalf("DeletePrefix returned nil despite locked directory %q remaining on disk", subDir)
		}
		var pathErr *os.PathError
		if !errors.As(derr, &pathErr) {
			t.Fatalf("DeletePrefix error %v does not wrap *os.PathError causality", derr)
		}
		if _, statErr := os.Stat(subDir); statErr != nil {
			t.Fatalf("expected locked subDir to remain on disk during failure, statErr=%v", statErr)
		}
		if got := readBackObject(t, fs, "local/book-sibling/keep.txt"); got != "stay" {
			t.Fatalf("sibling book damaged during failed DeletePrefix: got %q", got)
		}
		// Release handle and verify clean removal afterwards.
		_ = dirHandle.Close()
		if err := fs.DeletePrefix(ctx, "local/book-lock/"); err != nil {
			t.Fatalf("DeletePrefix after releasing handle failed: %v", err)
		}
		if _, statErr := os.Stat(filepath.Join(fs.Root(), "local", "book-lock")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected local/book-lock removed after handle release, statErr=%v", statErr)
		}
	})
}
