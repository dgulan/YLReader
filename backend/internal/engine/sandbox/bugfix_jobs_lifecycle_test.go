//go:build linux

package sandbox

import (
	"context"
	"errors"
	"go.uber.org/goleak"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestBatch2RealWorkerProbeAndSerial(t *testing.T) {
	path := os.Getenv("TEST_BATCH2_WORKER_SOCKET")
	if path == "" {
		t.Skip("requires separately isolated worker binary")
	}
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	entered, release, second := make(chan struct{}), make(chan struct{}), make(chan struct{})
	a, e := NewRemote(Config{}, workerHTTPFunc(func(c context.Context, _, _ string, _ []byte) ([]byte, error) {
		close(entered)
		select {
		case <-release:
			return []byte("first"), nil
		case <-c.Done():
			return nil, c.Err()
		}
	}), []string{path})
	if e != nil {
		t.Fatal(e)
	}
	b, e := NewRemote(Config{}, workerHTTPFunc(func(context.Context, string, string, []byte) ([]byte, error) {
		close(second)
		return []byte("second"), nil
	}), []string{path})
	if e != nil {
		t.Fatal(e)
	}
	if e = a.Probe(ctx); e != nil {
		t.Fatal(e)
	}
	done1, done2 := make(chan error, 1), make(chan error, 1)
	go func() {
		v, e := a.Eval(ctx, `java.ajax("https://synthetic.invalid/slow")`, nil)
		if e == nil && v != "first" {
			t.Errorf("first result %q", v)
		}
		done1 <- e
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first evaluation never started")
	}
	begin := time.Now()
	pc, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	e = a.Probe(pc)
	stop()
	if e != nil || time.Since(begin) >= 200*time.Millisecond {
		t.Errorf("probe blocked by Eval: %v elapsed=%v", e, time.Since(begin))
	}
	go func() {
		v, e := b.Eval(ctx, `java.ajax("https://synthetic.invalid/second")`, nil)
		if e == nil && v != "second" {
			t.Errorf("second result %q", v)
		}
		done2 <- e
	}()
	select {
	case <-second:
		t.Error("second evaluation overlapped first")
	case <-time.After(2100 * time.Millisecond):
	}
	close(release)
	if e = <-done1; e != nil {
		t.Error(e)
	}
	if e = <-done2; e != nil {
		t.Error(e)
	}
	if e = a.Probe(ctx); e != nil {
		t.Fatal(e)
	}
	if !t.Failed() {
		t.Log("same worker concurrent Probe <200ms and second Eval strictly serial")
	}
}

func TestBatch2WorkerListenerDrain(t *testing.T) {
	defer goleak.VerifyNone(t)
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "worker.sock")
	l, cleanup, e := listenWorkerSocket(path)
	if e != nil {
		t.Fatal(e)
	}
	defer cleanup()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveWorkerListener(ctx, l, workerHello{"cgroup-v2-v1", 128 << 20}, func() { t.Error("unexpected watchdog termination") })
	}()
	// An admitted Eval is active, another connection is only waiting for its frame.
	active, e := dialWorker(t.Context(), path)
	if e != nil {
		t.Fatal(e)
	}
	defer active.Close()
	if e = readWorkerHello(active); e != nil {
		t.Fatal(e)
	}
	if e = writeWorkerFrame(active, wireEval, 0, workerEval{Script: `java.ajax("https://synthetic.invalid/wait")`}); e != nil {
		t.Fatal(e)
	}
	if _, e = readWorkerFrame(active, func(k byte, s uint32) bool { return k == wireHTTP && s == 1 }); e != nil {
		t.Fatal(e)
	}
	idle, e := net.Dial("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	defer idle.Close()
	if e = readWorkerHello(idle); e != nil {
		t.Fatal(e)
	}
	cancel()
	select {
	case e = <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener shutdown did not join every connection")
	}
	t.Log("active and idle sessions drained, goleak verified after listener exit")
}

// This subprocess deliberately represents an uninterruptible evaluation. It
// uses the production watchdog, not a real malicious script or a live worker.
func TestBatch2WatchdogStuckFixture(t *testing.T) {
	path := os.Getenv("TEST_BATCH2_WATCHDOG_SOCKET")
	if path == "" {
		t.Skip("subprocess only")
	}
	l, cleanup, e := listenWorkerSocket(path)
	if e != nil {
		t.Fatal(e)
	}
	defer cleanup()
	c, e := l.Accept()
	if e != nil {
		t.Fatal(e)
	}
	if e = writeWorkerFrame(c, wireHello, 0, workerHello{"cgroup-v2-v1", 128 << 20}); e != nil {
		t.Fatal(e)
	}
	c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	watchWorker(ctx, make(chan struct{}), func() { os.Exit(124) })
	t.Fatal("stuck worker watchdog returned")
}
func TestBatch2ProbeAfterWatchdogTermination(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "watchdog.sock")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBatch2WatchdogStuckFixture$")
	cmd.Env = []string{"TEST_BATCH2_WATCHDOG_SOCKET=" + path}
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	joined := false
	defer func() {
		if !joined {
			cancel()
			<-done
		}
	}()
	for checkIPCSocket(path) != nil {
		select {
		case e := <-done:
			joined = true
			t.Fatalf("fixture ended before hello: %v", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	sb, e := NewRemote(Config{}, nil, []string{path})
	if e != nil {
		t.Fatal(e)
	}
	if e = sb.Probe(ctx); e != nil {
		t.Fatalf("healthy fixture hello: %v", e)
	}
	select {
	case e = <-done:
		joined = true
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 124 {
		t.Fatalf("watchdog process exit: %v", e)
	}
	if e = sb.Probe(ctx); !errors.Is(e, ErrWorkerUnavailable) {
		t.Fatalf("dead worker accepted: %v", e)
	}
	t.Log("stuck watchdog subprocess exited 124; stale socket Probe rejected")
}
