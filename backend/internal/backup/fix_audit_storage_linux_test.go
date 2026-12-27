//go:build linux

package backup

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"yreader/backend/internal/pkg/crypto"

	"golang.org/x/sys/unix"
	"yreader/backend/internal/pkg/storage"
)

func auditPrivateDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if e := os.Chmod(d, 0700); e != nil {
		t.Fatal(e)
	}
	return d
}
func TestAuditStorageP1_3AtomicRename(t *testing.T) {
	d := auditPrivateDir(t)
	fd, e := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(fd)
	if _, e = unix.InotifyAddWatch(fd, d, unix.IN_CREATE|unix.IN_MOVED_TO|unix.IN_DELETE); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(d, "result")
	if e = appAtomic(target, func(f *os.File) error { _, e := f.WriteString("fixture"); return e }); e != nil {
		t.Fatal(e)
	}
	buf := make([]byte, 8192)
	n, e := unix.Read(fd, buf)
	if e != nil {
		t.Fatal(e)
	}
	var mask uint32
	for off := 0; off+16 <= n; {
		m := binary.NativeEndian.Uint32(buf[off+4:])
		l := int(binary.NativeEndian.Uint32(buf[off+12:]))
		if off+16+l > n {
			t.Fatal("bad inotify record")
		}
		name := strings.TrimRight(string(buf[off+16:off+16+l]), "\x00")
		if name == "result" {
			mask |= m
		}
		off += 16 + l
	}
	if mask&unix.IN_MOVED_TO == 0 || mask&unix.IN_CREATE != 0 {
		t.Errorf("target publication is not atomic rename (mask %#x)", mask)
	}
	r, e := storage.OpenBackupFiles(d)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	f, e := r.Get(t.Context(), "result")
	if e != nil {
		t.Fatal(e)
	}
	got, e := io.ReadAll(f)
	f.Close()
	if e != nil || string(got) != "fixture" {
		t.Fatal(string(got), e)
	}
	if e = appAtomic(target, func(f *os.File) error { _, e := f.WriteString("overwrite"); return e }); !errors.Is(e, os.ErrExist) {
		t.Errorf("no-overwrite contract: %v", e)
	}
	got, e = os.ReadFile(target)
	if e != nil || string(got) != "fixture" {
		t.Fatal("overwritten target")
	}
}
func TestAuditStorageP2_12Filename(t *testing.T) {
	for _, name := range []string{".hidden", "colon:name", "line\nname"} {
		t.Run(name, func(t *testing.T) {
			d := auditPrivateDir(t)
			target := filepath.Join(d, name)
			e := appAtomic(target, func(f *os.File) error { _, e := f.WriteString("fixture"); return e })
			if e == nil {
				t.Errorf("archive published unreadable name %q", name)
			}
			if _, e = os.Stat(target); !errors.Is(e, os.ErrNotExist) {
				t.Errorf("forbidden archive landed %v", e)
			}
		})
	}
}
func TestAuditStorageP2_14StageBudget(t *testing.T) {
	d := auditPrivateDir(t)
	root, e := os.OpenRoot(d)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	const budget = 1 << 20
	cert := bytes.Repeat([]byte("c"), 700<<10)
	if e = root.WriteFile("input-library", cert, 0600); e != nil {
		t.Fatal(e)
	}
	var output bytes.Buffer
	tw := tar.NewWriter(&output)
	var peak int64
	_, e = appWriteMember(t.Context(), tw, root, "db/test", budget, func(w io.Writer) (int64, error) {
		_, e := w.Write(bytes.Repeat([]byte("x"), 400<<10))
		st, se := root.Stat("current")
		if se == nil {
			peak = int64(len(cert)) + st.Size()
		}
		return 1, e
	})
	if !errors.Is(e, ErrAppBudget) || peak > budget {
		t.Fatalf("stage budget not applied: peak=%d budget=%d err=%v", peak, budget, e)
	}
}

func TestAuditStorageP2_15BackupHeaderContract(t *testing.T) {
	ring, e := crypto.NewKeyring("audit", map[string][]byte{"audit": bytes.Repeat([]byte{42}, crypto.KeySize)})
	if e != nil {
		t.Fatal(e)
	}
	u, id := uuid.New(), uuid.New()
	for _, n := range []int{65536, 65537} {
		plain := []byte(`{"x":"` + strings.Repeat("a", n-8) + `"}`)
		enc, e := ring.Seal(plain, crypto.AAD(u, id))
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(map[string]string{crypto.EnvelopeKey: enc})
		if e != nil {
			t.Fatal(e)
		}
		v, e := newHeaderVerifier([]string{"audit"}, ring)
		if e != nil {
			t.Fatal(e)
		}
		e = v.check(u, id, raw)
		if n == 65536 && e != nil || n == 65537 && !errors.Is(e, ErrHeaderEnvelope) {
			t.Fatalf("backup plaintext header size=%d err=%v", n, e)
		}
	}
}
