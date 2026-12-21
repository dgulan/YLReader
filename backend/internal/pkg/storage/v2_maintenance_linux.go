//go:build linux

package storage

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// V2StorageLease holds a lock on the existing directory inode, not an
// replaceable file inside it. A product process holds it until shutdown.
// The maintenance command takes the exclusive form over the same local volume.
func V2StorageLease(root string, exclusive bool) (*os.File, error) {
	c, e := filepath.EvalSymlinks(root)
	if e != nil || !filepath.IsAbs(root) || c != root || filepath.Clean(root) != root {
		return nil, errors.New("v2 storage requires a canonical existing directory")
	}
	fd, e := unix.Open(root, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return nil, errors.New("v2 storage directory unavailable")
	}
	opt := unix.LOCK_SH
	if exclusive {
		opt = unix.LOCK_EX
	}
	if e = unix.Flock(fd, opt|unix.LOCK_NB); e != nil {
		unix.Close(fd)
		return nil, errors.New("v2 storage maintenance lock unavailable")
	}
	return os.NewFile(uintptr(fd), root), nil
}

func V2PublishLocal(root *os.File, staged string) error {
	return unix.Renameat2(int(root.Fd()), staged+"/local", int(root.Fd()), "local", unix.RENAME_NOREPLACE)
}
