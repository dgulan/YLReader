package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// LocalFS 是基于本地/挂载卷的 Provider 实现。
// 所有写操作先写同目录临时文件再 os.Rename，保证原子性并规避跨设备 EXDEV。
type LocalFS struct {
	root string
}

// NewLocalFS 创建本地存储；root 为空或无法创建时返回错误。
func NewLocalFS(root string) (*LocalFS, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("storage: empty root dir")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve root: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("storage: create root: %w", err)
	}
	return &LocalFS{root: abs}, nil
}

// Root 返回存储根目录（测试与运维用）。
func (l *LocalFS) Root() string { return l.root }

// validateKey 拒绝绝对路径、上跳与 NUL，防止越出 root。
func validateKey(key string) error {
	if key == "" || strings.ContainsAny(key, "\x00\\") || strings.HasPrefix(key, "/") {
		return ErrInvalidKey
	}
	for _, part := range strings.Split(key, "/") {
		if part == ".." || part == "." {
			return ErrInvalidKey
		}
	}
	cleanKey := filepath.Clean(key)
	if cleanKey == "." || cleanKey == "" ||
		strings.HasPrefix(cleanKey, "/") || strings.HasPrefix(cleanKey, `\`) ||
		strings.Contains(cleanKey, "\x00") {
		return ErrInvalidKey
	}
	for _, p := range strings.Split(filepath.ToSlash(cleanKey), "/") {
		if p == ".." {
			return ErrInvalidKey
		}
	}
	return nil
}

func (l *LocalFS) path(key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	return filepath.Join(l.root, filepath.FromSlash(filepath.Clean(key))), nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if err != nil {
		return n, err
	}
	if cerr := c.ctx.Err(); cerr != nil {
		return n, cerr
	}
	return n, nil
}

func (l *LocalFS) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	target, err := l.path(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("storage: nil reader for %s", key)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("storage: mkdir %s: %w", filepath.Dir(target), err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(target), ".yreader-put-*")
	if err != nil {
		return fmt.Errorf("storage: temp file: %w", err)
	}
	tmpName := tmp.Name()
	closed := false
	published := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !published {
			_ = os.Remove(tmpName)
		}
	}()

	cr := &ctxReader{ctx: ctx, r: r}
	if size >= 0 {
		written, err := io.Copy(tmp, io.LimitReader(cr, size))
		if err != nil {
			return fmt.Errorf("storage: write %s: %w", key, err)
		}
		if written != size {
			return fmt.Errorf("storage: size mismatch for %s: wrote %d, want %d", key, written, size)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		extra, extraErr := io.CopyN(io.Discard, cr, 1)
		if extra > 0 {
			return fmt.Errorf("storage: size mismatch for %s: input exceeds declared size %d", key, size)
		}
		if extraErr != nil && !errors.Is(extraErr, io.EOF) {
			return fmt.Errorf("storage: write %s: %w", key, extraErr)
		}
	} else {
		if _, err := io.Copy(tmp, cr); err != nil {
			return fmt.Errorf("storage: write %s: %w", key, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("storage: sync %s: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		closed = true
		return fmt.Errorf("storage: close %s: %w", key, err)
	}
	closed = true
	if err := ctx.Err(); err != nil {
		return err
	}
	// 同目录 Rename：同文件系统内原子替换，不会出现 EXDEV。
	// Rename 前复检 ctx.Err() 可拦截发布前已知取消；一旦 Rename 成功，对象已发布。
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("storage: rename %s: %w", key, err)
	}
	published = true
	if err := syncLocalParent(filepath.Dir(target)); err != nil {
		return fmt.Errorf("%w: sync parent directory: %v", ErrCommitUnknown, err)
	}
	return nil
}

// syncLocalParent persists the directory entry after atomic rename.
func syncLocalParent(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (l *LocalFS) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	target, err := l.path(key)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return f, nil
}

func (l *LocalFS) Delete(ctx context.Context, key string) error {
	target, err := l.path(key)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *LocalFS) Exists(ctx context.Context, key string) (bool, error) {
	target, err := l.path(key)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, statErr := os.Stat(target)
	if statErr == nil {
		return true, nil
	}
	if errors.Is(statErr, os.ErrNotExist) {
		return false, nil
	}
	return false, statErr
}

// DeletePrefix 递归删除前缀下的所有对象与空目录。
// 绑定根目录句柄逐级 Lstat 校验，拒绝任何符号链接（含悬空链接）以防止越界删除或清理假成功。
func (l *LocalFS) DeletePrefix(ctx context.Context, prefix string) error {
	rel := strings.TrimSuffix(prefix, "/")
	if err := validateKey(rel); err != nil {
		return err
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("storage: open root: %w", err)
	}
	defer root.Close()

	// Walk every ancestor component via Lstat so neither an intermediate
	// symlink nor a dangling leaf symlink can be followed or treated as absent.
	parts := strings.Split(rel, "/")
	cur := ""
	var leafInfo os.FileInfo
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		info, lerr := root.Lstat(cur)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("storage: lstat %s: %w", cur, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("storage: symlink rejected at %s", cur)
		}
		leafInfo = info
	}
	if leafInfo == nil {
		return nil
	}
	if !leafInfo.IsDir() {
		if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("storage: remove %s: %w", rel, err)
		}
		return nil
	}
	return deleteRootTree(ctx, root, rel)
}

func deleteRootTree(ctx context.Context, root *os.Root, relDir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := root.Open(relDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("storage: open dir %s: %w", relDir, err)
	}
	entries, readErr := f.ReadDir(-1)
	closeErr := f.Close()
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("storage: readdir %s: %w", relDir, readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("storage: close dir %s: %w", relDir, closeErr)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		childRel := relDir + "/" + entry.Name()
		info, lerr := root.Lstat(childRel)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("storage: lstat %s: %w", childRel, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("storage: symlink rejected at %s", childRel)
		}
		if info.IsDir() {
			if err := deleteRootTree(ctx, root, childRel); err != nil {
				return err
			}
			continue
		}
		if err := root.Remove(childRel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("storage: remove %s: %w", childRel, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.Remove(relDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("storage: remove dir %s: %w", relDir, err)
	}
	return nil
}
