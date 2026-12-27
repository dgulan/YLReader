package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"
	"yreader/backend/internal/repository"
)

const (
	coverDiskBudget  = 128 << 20
	coverOwnerBudget = 64 << 20
	coverMaxEntries  = 4096
	coverMaxFlights  = 24
	coverTTL         = 24 * time.Hour
	coverStage       = ".cover-staging"
	coverMaxPixels   = 12_000_000
)

type coverRecord struct {
	size              int64
	created, accessed time.Time
}

type coverFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	data    []byte
	mime    string
	err     error
}

type coverCache struct {
	mu        sync.Mutex
	ioMu      sync.Mutex
	root      *os.Root
	lock      *os.File
	diskOK    bool
	index     map[string]coverRecord
	owners    map[string]int64
	size      int64
	flights   map[string]*coverFlight
	producers chan struct{}
	decoders  chan struct{}
	ctx       context.Context
	stop      context.CancelFunc
	wg        sync.WaitGroup
}

// WithCoverCache mounts a separate, disposable App-only cache. Failure to
// acquire it leaves the pre-existing authorized cover path available.
func (s *BookService) WithCoverCache(ctx context.Context, dir, store string) func() {
	if dir == "" {
		return func() {}
	}
	d, e1 := os.Lstat(dir)
	st, e2 := os.Stat(store)
	if e1 != nil || e2 != nil || !d.IsDir() || d.Mode().Perm() != 0700 ||
		os.SameFile(d, st) || overlapsCoverRoot(dir, store) {
		s.log.Warn("cover cache unavailable; using uncached covers")
		return func() {}
	}
	c, err := openCoverCache(ctx, dir)
	if err != nil {
		s.log.Warn("cover cache unavailable; using uncached covers")
		return func() {}
	}
	s.coverCache = c
	return func() {
		c.mu.Lock()
		c.stop()
		c.mu.Unlock()
		c.wg.Wait()
		c.ioMu.Lock()
		defer c.ioMu.Unlock()
		c.diskOK = false
		_ = c.root.Close()
		_ = c.lock.Close()
	}
}

func overlapsCoverRoot(a, b string) bool {
	a, e1 := filepath.EvalSymlinks(a)
	b, e2 := filepath.EvalSymlinks(b)
	if e1 != nil || e2 != nil {
		return true
	}
	a, e1 = filepath.Abs(a)
	b, e2 = filepath.Abs(b)
	if e1 != nil || e2 != nil {
		return true
	}
	nested := func(root, target string) bool {
		p, e := filepath.Rel(root, target)
		return e != nil || (p != ".." && !strings.HasPrefix(p, ".."+string(filepath.Separator)))
	}
	return nested(a, b) || nested(b, a)
}

func openCoverCache(parent context.Context, dir string) (*coverCache, error) {
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	lock, e := r.Open(".")
	if e != nil {
		_ = r.Close()
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			_ = lock.Close()
			_ = r.Close()
		}
	}()
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		return nil, e
	}
	entries, e := lock.ReadDir(coverMaxEntries + 2)
	if e != nil && !errors.Is(e, io.EOF) {
		return nil, e
	}
	if len(entries) > coverMaxEntries+1 {
		return nil, errors.New("excess entries in cache volume")
	}
	c := &coverCache{root: r, lock: lock, diskOK: true, index: map[string]coverRecord{}, owners: map[string]int64{}, flights: map[string]*coverFlight{}, producers: make(chan struct{}, 4), decoders: make(chan struct{}, 2)}
	now := time.Now()
	for _, it := range entries {
		name := it.Name()
		if !validCoverCacheName(name) && name != coverStage {
			return nil, errors.New("unexpected cover cache member")
		}
		info, e := it.Info()
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return nil, errors.New("unsafe cover cache member")
		}
		if name == coverStage || info.Size() <= sha256.Size || info.Size() > maxCoverProxyBytes+sha256.Size || !freshCover(info.ModTime(), now) {
			if e = r.Remove(name); e != nil {
				return nil, e
			}
			continue
		}
		x := coverRecord{info.Size(), info.ModTime(), info.ModTime()}
		c.index[name] = x
		c.size += x.size
		c.owners[name[:36]] += x.size
	}
	for owner := range c.owners {
		for c.owners[owner] > coverOwnerBudget {
			if !c.evict(owner, now) {
				return nil, errors.New("owner cache eviction failed")
			}
		}
	}
	for c.size > coverDiskBudget || len(c.index) > coverMaxEntries {
		if !c.evict("", now) {
			return nil, errors.New("cache eviction failed")
		}
	}
	c.ctx, c.stop = context.WithCancel(parent)
	ok = true
	return c, nil
}

func validCoverCacheName(n string) bool {
	if len(n) != 105 || n[36] != '-' || n[101:] != ".img" {
		return false
	}
	if u, e := uuid.Parse(n[:36]); e != nil || u.String() != n[:36] {
		return false
	}
	for i := 37; i < 101; i++ {
		b := n[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}
func freshCover(t, now time.Time) bool { return !t.After(now) && now.Sub(t) < coverTTL }

func (c *coverCache) discard(name string) bool {
	r, ok := c.index[name]
	if !ok {
		return false
	}
	if err := c.root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	delete(c.index, name)
	c.size -= r.size
	o := name[:36]
	c.owners[o] -= r.size
	if c.owners[o] == 0 {
		delete(c.owners, o)
	}
	return true
}
func (c *coverCache) evict(owner string, now time.Time) bool {
	var oldest string
	for k, r := range c.index {
		if owner != "" && k[:36] != owner {
			continue
		}
		if !freshCover(r.created, now) {
			return c.discard(k)
		}
		if oldest == "" || r.accessed.Before(c.index[oldest].accessed) {
			oldest = k
		}
	}
	return oldest != "" && c.discard(oldest)
}
func (c *coverCache) read(name string) ([]byte, string) {
	c.ioMu.Lock()
	defer c.ioMu.Unlock()
	r, ok := c.index[name]
	if !ok || !c.diskOK {
		return nil, ""
	}
	now := time.Now()
	if freshCover(r.created, now) {
		f, e := c.root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if e == nil {
			st, e := f.Stat()
			if e == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0600 && st.Size() == r.size {
				b, e := io.ReadAll(io.LimitReader(f, r.size+1))
				if e == nil && int64(len(b)) == r.size {
					out := b[sha256.Size:]
					sum := sha256.Sum256(out)
					ct := coverMediaType(out)
					if bytes.Equal(sum[:], b[:sha256.Size]) && (ct == "image/jpeg" || ct == "image/png") {
						_ = f.Close()
						r.accessed = now
						c.index[name] = r
						return out, ct
					}
				}
			}
			_ = f.Close()
		}
	}
	if !c.discard(name) {
		c.diskOK = false
	}
	return nil, ""
}
func (c *coverCache) write(name string, b []byte) {
	c.ioMu.Lock()
	defer c.ioMu.Unlock()
	if !c.diskOK {
		return
	}
	size := int64(len(b) + sha256.Size)
	if size <= sha256.Size || size > maxCoverProxyBytes+sha256.Size {
		return
	}
	if _, ok := c.index[name]; ok && !c.discard(name) {
		c.diskOK = false
		return
	}
	now := time.Now()
	o := name[:36]
	for c.owners[o]+size > coverOwnerBudget {
		if !c.evict(o, now) {
			c.diskOK = false
			return
		}
	}
	for len(c.index) >= coverMaxEntries || c.size+size > coverDiskBudget {
		if !c.evict("", now) {
			c.diskOK = false
			return
		}
	}
	f, e := c.root.OpenFile(coverStage, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if e != nil {
		c.diskOK = false
		return
	}
	sum := sha256.Sum256(b)
	_, e = f.Write(sum[:])
	if e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e == nil {
		e = c.root.Rename(coverStage, name)
	}
	if e != nil {
		if err := c.root.Remove(coverStage); err != nil {
			c.diskOK = false
		}
		return
	}
	c.index[name] = coverRecord{size, now, now}
	c.owners[o] += size
	c.size += size
}

// Keep an upstream request alive only while at least one authenticated caller
// is waiting. The registry and producer pool are bounded independently.
func (c *coverCache) get(ctx context.Context, key string, fetch func(context.Context) ([]byte, string, error)) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if c.ctx.Err() != nil {
		return nil, "", repository.ErrNotFound
	}
	// Authenticated hot disk reads do not compete with bounded network flights.
	// FetchCover still validates the owner and current revision before returning.
	if data, mime := c.read(key); data != nil {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if c.ctx.Err() != nil {
			return nil, "", repository.ErrNotFound
		}
		return data, mime, nil
	}
	c.mu.Lock()
	x, ok := c.flights[key]
	if !ok {
		if c.ctx.Err() != nil || len(c.flights) >= coverMaxFlights {
			c.mu.Unlock()
			return nil, "", repository.ErrNotFound
		}
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		x = &coverFlight{done: make(chan struct{}), cancel: cancel}
		c.flights[key] = x
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			stop := context.AfterFunc(c.ctx, cancel)
			defer stop()
			defer cancel()
			var data []byte
			var mime string
			var err error
			select {
			case c.producers <- struct{}{}:
				data, mime, err = c.fill(work, key, fetch)
				<-c.producers
			case <-work.Done():
				err = work.Err()
			}
			c.mu.Lock()
			x.data, x.mime, x.err = data, mime, err
			if c.flights[key] == x {
				delete(c.flights, key)
			}
			close(x.done)
			c.mu.Unlock()
		}()
	}
	x.waiters++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		x.waiters--
		if x.waiters == 0 {
			if c.flights[key] == x {
				delete(c.flights, key)
			}
			x.cancel()
		}
		c.mu.Unlock()
	}()
	select {
	case <-x.done:
		if e := ctx.Err(); e != nil {
			return nil, "", e
		}
		return x.data, x.mime, x.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

func (c *coverCache) fill(ctx context.Context, key string, fetch func(context.Context) ([]byte, string, error)) ([]byte, string, error) {
	if e := ctx.Err(); e != nil {
		return nil, "", e
	}
	if d, ct := c.read(key); d != nil {
		return d, ct, nil
	}
	d, ct, e := fetch(ctx)
	if e != nil {
		return nil, "", e
	}
	if ct != "image/png" && ct != "image/jpeg" {
		return d, ct, nil
	} // legacy formats are not decoded or persisted here
	select {
	case c.decoders <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	out, e := coverThumbnail(d, ct)
	<-c.decoders
	if e != nil {
		return nil, "", e
	}
	if e := ctx.Err(); e != nil {
		return nil, "", e
	}
	c.write(key, out)
	return out, ct, nil
}

type cappedCoverBuffer struct{ bytes.Buffer }

func (b *cappedCoverBuffer) Write(p []byte) (int, error) {
	if len(p) > maxCoverProxyBytes-b.Len() {
		return 0, repository.ErrNotFound
	}
	return b.Buffer.Write(p)
}
func coverThumbnail(d []byte, ct string) ([]byte, error) {
	if len(d) == 0 || len(d) > maxCoverProxyBytes {
		return nil, repository.ErrNotFound
	}
	var cfg image.Config
	var e error
	if ct == "image/png" {
		cfg, e = png.DecodeConfig(bytes.NewReader(d))
	} else {
		cfg, e = jpeg.DecodeConfig(bytes.NewReader(d))
	}
	w, h := cfg.Width, cfg.Height
	if e != nil || w < 1 || h < 1 || w > 8192 || h > 8192 || w > coverMaxPixels/h {
		return nil, repository.ErrNotFound
	}
	var src image.Image
	if ct == "image/png" {
		src, e = png.Decode(bytes.NewReader(d))
	} else {
		src, e = jpeg.Decode(bytes.NewReader(d))
	}
	if e != nil {
		return nil, repository.ErrNotFound
	}
	if w <= 480 && h <= 960 {
		return d, nil
	}
	nw, nh := w, h
	if nw > 480 {
		nw = 480
		nh = max(1, h*480/w)
	}
	if nh > 960 {
		nw = max(1, nw*960/nh)
		nh = 960
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	b := src.Bounds()
	for y := 0; y < nh; y++ {
		for x := 0; x < nw; x++ {
			dst.Set(x, y, src.At(b.Min.X+(2*x+1)*w/(2*nw), b.Min.Y+(2*y+1)*h/(2*nh)))
		}
	}
	var out cappedCoverBuffer
	if ct == "image/png" {
		e = png.Encode(&out, dst)
	} else {
		e = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80})
	}
	if e != nil {
		return nil, repository.ErrNotFound
	}
	return out.Bytes(), nil
}

func coverCacheKey(user, book uuid.UUID, fields []string) string {
	var in bytes.Buffer
	in.Write(book[:])
	for _, v := range fields { // each field is length-separated even if it contains line breaks
		in.WriteString(strconv.Itoa(len(v)))
		in.WriteByte(':')
		in.WriteString(v)
	}
	sum := sha256.Sum256(in.Bytes())
	return user.String() + "-" + hex.EncodeToString(sum[:]) + ".img"
}
