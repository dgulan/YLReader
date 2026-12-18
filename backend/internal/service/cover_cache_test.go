package service

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func coverPixels(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.SetNRGBA(w/2, h/2, color.NRGBA{R: 255, A: 123})
	var b bytes.Buffer
	if e := png.Encode(&b, img); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestCoverThumbnailBoundsAndTransparency(t *testing.T) {
	d := coverPixels(t, 840, 1680)
	out, e := coverThumbnail(d, "image/png")
	if e != nil {
		t.Fatal(e)
	}
	im, e := png.Decode(bytes.NewReader(out))
	if e != nil {
		t.Fatal(e)
	}
	if im.Bounds().Dx() != 480 || im.Bounds().Dy() != 960 {
		t.Fatalf("dimensions %v", im.Bounds())
	}
	if _, _, _, alpha := im.At(0, 0).RGBA(); alpha != 0 {
		t.Fatal("transparency lost")
	}
	if _, e := coverThumbnail(d[:len(d)/2], "image/png"); e == nil {
		t.Fatal("truncated cover accepted")
	}
}
func TestCoverDiskCacheRestartAndIsolation(t *testing.T) {
	d := t.TempDir()
	u, b := uuid.New(), uuid.New()
	key := coverCacheKey(u, b, []string{"scope", "https://example.test/a?x=1", "rev1"})
	separate := coverCacheKey(uuid.New(), b, []string{"scope", "https://example.test/a?x=1", "rev1"})
	next := coverCacheKey(u, b, []string{"scope", "https://example.test/a?x=1", "rev2"})
	if !validCoverCacheName(key) || key == separate || key == next {
		t.Fatal("invalid or colliding key")
	}
	c, e := openCoverCache(t.Context(), d)
	if e != nil {
		t.Fatal(e)
	}
	if competing, e := openCoverCache(t.Context(), d); e == nil {
		competing.stop()
		t.Fatal("volume lock allowed competing writer")
	}
	data := coverPixels(t, 24, 36)
	c.write(key, data)
	c.stop()
	c.root.Close()
	c.lock.Close()
	c, e = openCoverCache(t.Context(), d)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { c.stop(); c.root.Close(); c.lock.Close() }()
	got, ct := c.read(key)
	if ct != "image/png" || !bytes.Equal(got, data) {
		t.Fatal("persisted image unreadable")
	}
	for _, other := range []string{separate, next} {
		if b, _ := c.read(other); b != nil {
			t.Fatal("cache leaked across revision or owner")
		}
	}
	if e := os.WriteFile(filepath.Join(d, key), bytes.Repeat([]byte("x"), len(data)+32), 0600); e != nil {
		t.Fatal(e)
	}
	if b, _ := c.read(key); b != nil {
		t.Fatal("corrupt payload accepted")
	}
}
func TestCoverSameKeyCoalescedCancellation(t *testing.T) {
	c, e := openCoverCache(t.Context(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer func() { c.stop(); c.wg.Wait(); c.root.Close(); c.lock.Close() }()
	key := coverCacheKey(uuid.New(), uuid.New(), []string{"scope"})
	data := coverPixels(t, 24, 36)
	var calls atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	fetch := func(ctx context.Context) ([]byte, string, error) {
		if calls.Add(1) == 1 {
			close(start)
		}
		select {
		case <-release:
			return data, "image/png", nil
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { _, _, e := c.get(ctx, key, fetch); first <- e }()
	<-start
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Go(func() {
			got, _, e := c.get(t.Context(), key, fetch)
			if e != nil || !bytes.Equal(got, data) {
				t.Errorf("joined request failed: %v", e)
			}
		})
	}
	deadline := time.Now().Add(time.Second)
	joined := false
	for time.Now().Before(deadline) {
		c.mu.Lock()
		n := c.flights[key].waiters
		c.mu.Unlock()
		if n == 6 {
			joined = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if e := <-first; e == nil {
		t.Error("canceled caller received data")
	}
	close(release)
	wg.Wait()
	if !joined || calls.Load() != 1 {
		t.Fatalf("joined=%v upstream calls=%d", joined, calls.Load())
	}
}
func TestCoverCacheRejectsUnexpectedAndSymbolicMembers(t *testing.T) {
	d := t.TempDir()
	name := coverCacheKey(uuid.New(), uuid.New(), []string{"scope"})
	target := filepath.Join(t.TempDir(), "unrelated")
	if e := os.WriteFile(target, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, filepath.Join(d, name)); e != nil {
		t.Fatal(e)
	}
	if c, e := openCoverCache(t.Context(), d); e == nil {
		c.stop()
		c.root.Close()
		c.lock.Close()
		t.Fatal("symlink accepted")
	}
	b, e := os.ReadFile(target)
	if e != nil || string(b) != "untouched" {
		t.Fatal("unrelated file changed")
	}
}
