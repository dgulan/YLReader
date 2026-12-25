package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
