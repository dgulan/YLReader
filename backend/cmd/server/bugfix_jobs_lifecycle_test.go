package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"yreader/backend/internal/engine/sandbox"
)

func TestBatch2StartupAndShutdownWiring(t *testing.T) {
	data, e := os.ReadFile("main.go")
	if e != nil {
		t.Fatal(e)
	}
	s := string(data)
	if !strings.Contains(s, "probeSandboxStartup(ctx, sb.Probe,") {
		t.Error("startup still makes only a single probe")
	}
	if !strings.Contains(s, "wp.Start(ctx)") || strings.Contains(s, "wp.Start(shutdownCtx)") {
		t.Error("signal cancellation bypasses worker Shutdown")
	}
}

func TestBatch2DelayedSocketStartup(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "delayed.sock")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(400 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if e != nil {
			t.Error(e)
			return
		}
		defer l.Close()
		if e = os.Chmod(path, 0600); e != nil {
			t.Error(e)
			return
		}
		close(ready)
		stop := context.AfterFunc(ctx, func() { l.Close() })
		defer stop()
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		body := []byte(`{"profile":"cgroup-v2-v1","memory_max":134217728}`)
		var h [13]byte
		copy(h[:4], "YLW1")
		h[4] = 1
		binary.BigEndian.PutUint32(h[9:], uint32(len(body)))
		_, _ = c.Write(append(h[:], body...))
	}()
	defer func() { cancel(); <-done }()
	sb, e := sandbox.NewRemote(sandbox.Config{}, nil, []string{path})
	if e != nil {
		t.Fatal(e)
	}
	if e = probeSandboxStartup(ctx, sb.Probe, 5*time.Second, 150*time.Millisecond); e != nil {
		t.Fatalf("delayed socket startup not recovered: %v", e)
	}
	select {
	case <-ready:
	default:
		t.Fatal("probe before delayed socket bind")
	}
}

func TestBatch2StartupProbeBound(t *testing.T) {
	begin := time.Now()
	var attempts atomic.Int32
	unavailable := errors.New("synthetic unavailable")
	e := probeSandboxStartup(t.Context(), func(c context.Context) error { attempts.Add(1); return unavailable }, 5*time.Second, 150*time.Millisecond)
	elapsed := time.Since(begin)
	if !errors.Is(e, unavailable) || attempts.Load() < 2 || elapsed < 5*time.Second || elapsed > 5500*time.Millisecond {
		t.Fatalf("startup bound: %v attempts=%d elapsed=%v", e, attempts.Load(), elapsed)
	}
	attempts.Store(0)
	begin = time.Now()
	if e = probeSandboxStartup(t.Context(), func(context.Context) error { attempts.Add(1); return nil }, 5*time.Second, time.Second); e != nil || attempts.Load() != 1 || time.Since(begin) > 200*time.Millisecond {
		t.Fatalf("ready worker delayed: %v", e)
	}
}
