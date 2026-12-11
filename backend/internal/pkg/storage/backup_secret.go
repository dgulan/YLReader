package storage

import (
	"context"
	"io"
	"path/filepath"
	"runtime"
	"strings"
)

// ReadBackupSecret reads through the same private-directory/file checks as
// control data. It never follows a public or linked key/DSN file.
func ReadBackupSecret(ctx context.Context, path string, max int64) ([]byte, error) {
	if !filepath.IsAbs(path) || max < 1 || max > 1<<20 {
		return nil, ErrInvalidKey
	}
	dir, name := filepath.Dir(path), filepath.Base(path)
	if runtime.GOOS == "linux" {
		if !validLinuxBackupSecretPath(path, dir, name) {
			return nil, ErrInvalidKey
		}
		if e := ctx.Err(); e != nil {
			return nil, e
		}
	}
	files, e := OpenBackupFiles(dir)
	if e != nil {
		return nil, e
	}
	defer files.Close()
	r, e := files.Get(ctx, name)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	data, e := io.ReadAll(io.LimitReader(contextReaderPortable{ctx, r}, max+1))
	if e != nil {
		return nil, e
	}
	if int64(len(data)) > max {
		return nil, ErrUnsafeStorage
	}
	if runtime.GOOS == "linux" {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
	}
	return data, nil
}

// Check the original spelling before the directory and basename can mask
// noncanonical components. Retain the existing Linux private-file name rules.
func validLinuxBackupSecretPath(path, dir, name string) bool {
	if filepath.Clean(path) != path || dir == string(filepath.Separator) ||
		strings.ContainsRune(path, 0) || strings.HasPrefix(name, ".") ||
		strings.ContainsAny(name, "\\:") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

type contextReaderPortable struct {
	context.Context
	io.Reader
}

func (r contextReaderPortable) Read(p []byte) (int, error) {
	if e := r.Err(); e != nil {
		return 0, e
	}
	return r.Reader.Read(p)
}
