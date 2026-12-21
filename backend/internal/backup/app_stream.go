package backup

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/pkg/storage"
)

const appDomain = "YLREADER-V2-APP-BACKUP-2\n"
const appBlock = 1 << 20
const DefaultAppBudget = 4 << 30
const appMaxBudget = 64 << 30

var ErrAppBudget = errors.New("application archive exceeds the selected private disk budget")

type appFrame struct {
	key    cipher.AEAD
	header []byte
	seq    uint64
}

func (f *appFrame) aad(n uint32) []byte {
	var identity [12]byte
	binary.BigEndian.PutUint64(identity[:8], f.seq)
	binary.BigEndian.PutUint32(identity[8:], n)
	return append(bytes.Clone(f.header), identity[:]...)
}

type appWriteStream struct {
	appFrame
	out       io.Writer
	pending   []byte
	ctx       context.Context
	remaining int64
}

func newAppWriter(ctx context.Context, out io.Writer, key cipher.AEAD, budget int64) (*appWriteStream, error) {
	header := append([]byte(appDomain), make([]byte, 32)...)
	if _, e := rand.Read(header[len(appDomain):]); e != nil {
		return nil, e
	}
	if _, e := out.Write(header); e != nil {
		return nil, e
	}
	return &appWriteStream{appFrame: appFrame{key: key, header: header}, out: out, ctx: ctx, remaining: budget, pending: make([]byte, 0, appBlock)}, nil
}
func (s *appWriteStream) frame(plain []byte) error {
	if e := s.ctx.Err(); e != nil {
		return e
	}
	n := uint32(len(plain))
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], n)
	if _, e := s.out.Write(prefix[:]); e != nil {
		return e
	}
	sealed := s.key.Seal(nil, nil, plain, s.aad(n))
	if _, e := s.out.Write(sealed); e != nil {
		return e
	}
	s.seq++
	return nil
}
func (s *appWriteStream) Write(p []byte) (int, error) {
	if int64(len(p)) > s.remaining {
		return 0, ErrAppBudget
	}
	s.remaining -= int64(len(p))
	total := len(p)
	for len(p) > 0 {
		n := min(appBlock-len(s.pending), len(p))
		s.pending = append(s.pending, p[:n]...)
		p = p[n:]
		if len(s.pending) == appBlock {
			if e := s.frame(s.pending); e != nil {
				return total - len(p), e
			}
			s.pending = s.pending[:0]
		}
	}
	return total, nil
}
func (s *appWriteStream) finish() error {
	defer clear(s.pending[:cap(s.pending)])
	if len(s.pending) > 0 {
		if e := s.frame(s.pending); e != nil {
			return e
		}
	}
	return s.frame(nil)
}

type appReadStream struct {
	appFrame
	raw       io.Reader
	pending   []byte
	final     bool
	ctx       context.Context
	remaining int64
}

func newAppReader(ctx context.Context, raw io.Reader, key cipher.AEAD, budget int64) (*appReadStream, error) {
	header := make([]byte, len(appDomain)+32)
	if _, e := io.ReadFull(raw, header); e != nil || string(header[:len(appDomain)]) != appDomain {
		return nil, ErrV2Format
	}
	return &appReadStream{appFrame: appFrame{key: key, header: header}, raw: raw, ctx: ctx, remaining: budget}, nil
}
func (s *appReadStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if e := s.ctx.Err(); e != nil {
		return 0, e
	}
	if len(s.pending) == 0 {
		if s.final {
			return 0, io.EOF
		}
		var prefix [4]byte
		if _, e := io.ReadFull(s.raw, prefix[:]); e != nil {
			return 0, ErrV2Auth
		}
		n := binary.BigEndian.Uint32(prefix[:])
		if n > appBlock {
			return 0, ErrV2Format
		}
		if int64(n) > s.remaining {
			return 0, ErrAppBudget
		}
		s.remaining -= int64(n)
		sealed := make([]byte, int(n)+s.key.Overhead())
		if _, e := io.ReadFull(s.raw, sealed); e != nil {
			return 0, ErrV2Auth
		}
		plain, e := s.key.Open(nil, nil, sealed, s.aad(n))
		if e != nil {
			return 0, ErrV2Auth
		}
		s.seq++
		if n == 0 {
			var next [1]byte
			if m, e := s.raw.Read(next[:]); m != 0 || e != io.EOF {
				return 0, ErrV2Auth
			}
			s.final = true
			return 0, io.EOF
		}
		s.pending = plain
	}
	n := copy(p, s.pending)
	clear(s.pending[:n])
	s.pending = s.pending[n:]
	return n, nil
}

func validAppBudget(n int64) bool { return n >= appBlock && n <= appMaxBudget }

// The final file name is never overwritten; verify temporary bytes before publishing.
func appAtomic(path string, produce func(*os.File) error) error {
	dir := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ErrV2Format
	}
	if real, e := filepath.EvalSymlinks(dir); e != nil || real != dir {
		return ErrV2Format
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return ErrV2Format
	}
	defer r.Close()
	st, e := r.Stat(".")
	if e != nil || st.Mode().Perm()&0077 != 0 {
		return ErrV2Format
	}
	name := ".ylreader-app-backup-" + uuid.NewString()
	f, e := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer r.Remove(name)
	e = produce(f)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	if e = r.Link(name, filepath.Base(path)); e != nil {
		return e
	}
	df, e := r.Open(".")
	if e != nil {
		return e
	}
	defer df.Close()
	return df.Sync()
}

func appPrivateInput(ctx context.Context, path string) (io.ReadCloser, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrV2Format
	}
	r, e := storage.OpenBackupFiles(filepath.Dir(path))
	if e != nil {
		return nil, ErrV2Format
	}
	defer r.Close()
	f, e := r.Get(ctx, filepath.Base(path))
	if e != nil {
		return nil, ErrV2Format
	}
	return f, nil
}

// Duration is finite and scoped to one CLI operation; do not change application timeouts.
func ValidAppWindow(d time.Duration) bool { return d >= time.Second && d <= 2*time.Hour }
