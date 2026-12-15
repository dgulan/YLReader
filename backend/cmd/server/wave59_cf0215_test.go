package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	wave59HelperEnv       = "WAVE59_CF0215_HELPER"
	wave59ObserveDSNEnv   = "WAVE59_CF0215_OBSERVE_DSN"
	wave59AppNameEnv      = "WAVE59_CF0215_APP_NAME"
	wave59PostDBGuard     = "invalid-redis-scheme://w59-post-db-guard"
	wave59DeferMarker     = "WAVE59_DEFER_EXECUTED"
	wave59RunErrPrefix    = "WAVE59_RUN_ERR="
	wave59RunOKMarker     = "WAVE59_RUN_OK"
	wave59ElapsedMsPrefix = "WAVE59_ELAPSED_MS="
	wave59PGActivePrefix  = "WAVE59_PG_ACTIVE_AFTER_RETURN="
	wave59ValidSecret     = "0123456789abcdef0123456789abcdef"
)

// TestWave59CF0215HelperRun invokes the real production run() inside an isolated
// subprocess so startup timeouts, errors, logs, and defer pool.Close() cleanup
// are observed directly without modifying production entrypoints.
func TestWave59CF0215HelperRun(t *testing.T) {
	if os.Getenv(wave59HelperEnv) != "run" {
		return
	}
	defer fmt.Fprintln(os.Stderr, wave59DeferMarker)

	start := time.Now()
	err := run()
	elapsedMs := time.Since(start).Milliseconds()
	fmt.Fprintf(os.Stderr, "%s%d\n", wave59ElapsedMsPrefix, elapsedMs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s%v\n", wave59RunErrPrefix, err)
	} else {
		fmt.Fprintln(os.Stderr, wave59RunOKMarker)
	}

	observeDSN := strings.TrimSpace(os.Getenv(wave59ObserveDSNEnv))
	appName := strings.TrimSpace(os.Getenv(wave59AppNameEnv))
	if observeDSN != "" && appName != "" {
		active, qerr := wave59ObserveActiveAppConns(observeDSN, appName)
		if qerr != nil {
			fmt.Fprintf(os.Stderr, "WAVE59_PG_OBSERVE_ERR=%v\n", qerr)
		} else {
			fmt.Fprintf(os.Stderr, "%s%d\n", wave59PGActivePrefix, active)
		}
	}
}

// TestWave59CF0215HelperMain invokes the real top-level main() in a subprocess
// to verify the process exit-code contract under startup DB timeout.
func TestWave59CF0215HelperMain(t *testing.T) {
	if os.Getenv(wave59HelperEnv) != "main" {
		return
	}
	// The helper process is a go test binary; emulate the historical server CLI, not go test flags.
	os.Args = os.Args[:1]
	main()
}

func wave59ObserveActiveAppConns(dsn, appName string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return -1, err
	}
	defer pool.Close()

	deadline := time.Now().Add(2 * time.Second)
	last := -1
	for {
		var count int
		err := pool.QueryRow(ctx,
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1`,
			appName,
		).Scan(&count)
		if err != nil {
			return -1, err
		}
		last = count
		if count == 0 || time.Now().After(deadline) {
			return last, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func wave59RequireTestDB(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		if strings.TrimSpace(os.Getenv("YLREADER_REQUIRE_REAL_PG")) == "1" {
			t.Fatalf("YLREADER_REQUIRE_REAL_PG=1 but TEST_DATABASE_URL is empty")
		}
		t.Skip("TEST_DATABASE_URL not set")
	}
	return dsn
}

func wave59MutateDSN(t *testing.T, rawDSN string, mutate func(u *url.URL, q url.Values)) string {
	t.Helper()
	u, err := url.Parse(rawDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	q := u.Query()
	mutate(u, q)
	u.RawQuery = q.Encode()
	return u.String()
}

func wave59FreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free loopback port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func wave59AssertPortNotListening(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("expected %s not to be listening after startup failure", addr)
	}
}

type wave59SubprocessResult struct {
	ExitCode         int
	Elapsed          time.Duration
	WatchdogExceeded bool
	Stdout           string
	Stderr           string
}

func wave59RunSubprocess(t *testing.T, helperMode string, watchdog time.Duration, overrides map[string]string) wave59SubprocessResult {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	testName := "^TestWave59CF0215HelperRun$"
	if helperMode == "main" {
		testName = "^TestWave59CF0215HelperMain$"
	}
	ctx, cancel := context.WithTimeout(context.Background(), watchdog)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run="+testName, "-test.count=1")
	cmd.WaitDelay = 2 * time.Second

	stripPrefixes := []string{
		"ENVIRONMENT=",
		"JWT_SECRET=",
		"DATABASE_URL=",
		"LOCAL_IMPORT_TIMEOUT=",
		"STORAGE_DIR=",
		"YREADER_SANDBOX_",
		"YREADER_HEADER_KEY_",
		"SEED_USERNAME=",
		"SEED_PASSWORD=",
		"REDIS_URL=",
		"REDIS_ADDR=",
		"PORT=",
		"OPS_ADDR=",
		"PPROF_ENABLED=",
		"PGHOST=",
		"PGPORT=",
		"PGDATABASE=",
		"PGUSER=",
		"PGPASSWORD=",
		"PGPASSFILE=",
		"PGSERVICE=",
		"PGSERVICEFILE=",
		"PGSSLMODE=",
		"PGCONNECT_TIMEOUT=",
		"PGAPPNAME=",
		wave59HelperEnv + "=",
		wave59ObserveDSNEnv + "=",
		wave59AppNameEnv + "=",
	}
	env := make([]string, 0, len(os.Environ())+len(overrides)+1)
	for _, kv := range os.Environ() {
		skip := false
		for _, p := range stripPrefixes {
			if strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(p)) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	env = append(env, wave59HelperEnv+"="+helperMode)
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err = cmd.Run()
	elapsed := time.Since(start)
	watchdogExceeded := errors.Is(ctx.Err(), context.DeadlineExceeded)
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if !watchdogExceeded {
			t.Fatalf("subprocess exec error: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		} else {
			exitCode = -1
		}
	}
	return wave59SubprocessResult{
		ExitCode:         exitCode,
		Elapsed:          elapsed,
		WatchdogExceeded: watchdogExceeded,
		Stdout:           stdout.String(),
		Stderr:           stderr.String(),
	}
}

func wave59ExtractMarker(stderr, prefix string) (string, bool) {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix), true
		}
	}
	return "", false
}

func wave59ParseElapsedMs(t *testing.T, stderr string) time.Duration {
	t.Helper()
	raw, ok := wave59ExtractMarker(stderr, wave59ElapsedMsPrefix)
	if !ok {
		t.Fatalf("missing %s marker in stderr:\n%s", wave59ElapsedMsPrefix, stderr)
	}
	ms, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("parse elapsed ms %q: %v", raw, err)
	}
	return time.Duration(ms) * time.Millisecond
}

func wave59ParseJSONLogs(stdout string) []map[string]any {
	var logs []map[string]any
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err == nil {
			logs = append(logs, entry)
		}
	}
	return logs
}

func wave59HasLogMsg(logs []map[string]any, level, msg string) bool {
	for _, entry := range logs {
		if entry["msg"] == msg && (level == "" || entry["level"] == level) {
			return true
		}
	}
	return false
}

// wave59StalledPGListener accepts loopback TCP connections, drains the client's
// initial PostgreSQL StartupMessage, and deliberately stalls without replying
// until the client closes the connection or test cleanup terminates the fixture.
type wave59StalledPGListener struct {
	ln       net.Listener
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	mu          sync.Mutex
	conns       map[net.Conn]struct{}
	accepted    atomic.Int32
	activeConns atomic.Int32
}

func wave59StartStalledPGListener(t *testing.T) *wave59StalledPGListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen stalled loopback endpoint: %v", err)
	}
	s := &wave59StalledPGListener{
		ln:     ln,
		stopCh: make(chan struct{}),
		conns:  make(map[net.Conn]struct{}),
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.accepted.Add(1)
			s.activeConns.Add(1)
			s.mu.Lock()
			s.conns[conn] = struct{}{}
			s.mu.Unlock()

			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer func() {
					_ = c.Close()
					s.mu.Lock()
					delete(s.conns, c)
					s.mu.Unlock()
					s.activeConns.Add(-1)
				}()
				buf := make([]byte, 1024)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	t.Cleanup(func() {
		s.Close()
	})
	return s
}

func (s *wave59StalledPGListener) Addr() string {
	return s.ln.Addr().String()
}

func (s *wave59StalledPGListener) Close() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
		_ = s.ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})
}

func (s *wave59StalledPGListener) WaitAllClientsClosed(timeout time.Duration) (int32, int32, bool) {
	deadline := time.Now().Add(timeout)
	for {
		acc := s.accepted.Load()
		act := s.activeConns.Load()
		if acc > 0 && act == 0 {
			return acc, act, true
		}
		if time.Now().After(deadline) {
			return acc, act, false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// wave59PGProxy is a controlled loopback TCP forwarder in front of the dedicated
// synthetic PG instance, supporting either a bounded initial response delay or
// intercepting pgx's post-handshake "-- ping" query to prove startup Ping timeout
// independently of TCP connect_timeout.
type wave59PGProxy struct {
	ln       net.Listener
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	mu              sync.Mutex
	conns           map[net.Conn]struct{}
	accepted        atomic.Int32
	activeClients   atomic.Int32
	pingIntercepted atomic.Bool
}

func wave59StartRealPGProxy(t *testing.T, targetAddr string, mode string, initialDelay time.Duration) *wave59PGProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback pg proxy: %v", err)
	}
	p := &wave59PGProxy{
		ln:     ln,
		stopCh: make(chan struct{}),
		conns:  make(map[net.Conn]struct{}),
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			cConn, err := ln.Accept()
			if err != nil {
				return
			}
			p.accepted.Add(1)
			p.activeClients.Add(1)
			p.trackConn(cConn)

			p.wg.Add(1)
			go func(client net.Conn) {
				defer p.wg.Done()
				defer func() {
					p.untrackAndClose(client)
					p.activeClients.Add(-1)
				}()
				upstream, err := net.DialTimeout("tcp", targetAddr, 3*time.Second)
				if err != nil {
					return
				}
				p.trackConn(upstream)
				defer p.untrackAndClose(upstream)

				doneCopy := make(chan struct{})
				go func() {
					defer close(doneCopy)
					// Propagate upstream EOF (e.g. PG closing a CancelRequest socket)
					// back to the client so pgconn.CancelRequest completes promptly.
					defer func() { _ = client.Close() }()
					buf := make([]byte, 4096)
					delayed := false
					for {
						n, rerr := upstream.Read(buf)
						if n > 0 {
							if mode == "delay_handshake" && !delayed && initialDelay > 0 {
								delayed = true
								select {
								case <-time.After(initialDelay):
								case <-p.stopCh:
									return
								}
							}
							if _, werr := client.Write(buf[:n]); werr != nil {
								return
							}
						}
						if rerr != nil {
							return
						}
					}
				}()

				buf := make([]byte, 4096)
				stalled := false
				for {
					n, rerr := client.Read(buf)
					if n > 0 {
						chunk := buf[:n]
						if mode == "stall_ping" && !stalled && bytes.Contains(chunk, []byte("-- ping")) {
							stalled = true
							p.pingIntercepted.Store(true)
						}
						if !stalled {
							if _, werr := upstream.Write(chunk); werr != nil {
								break
							}
						}
					}
					if rerr != nil {
						break
					}
				}
				_ = upstream.Close()
				<-doneCopy
			}(cConn)
		}
	}()
	t.Cleanup(func() {
		p.Close()
	})
	return p
}

func (p *wave59PGProxy) trackConn(c net.Conn) {
	p.mu.Lock()
	p.conns[c] = struct{}{}
	p.mu.Unlock()
}

func (p *wave59PGProxy) untrackAndClose(c net.Conn) {
	_ = c.Close()
	p.mu.Lock()
	delete(p.conns, c)
	p.mu.Unlock()
}

func (p *wave59PGProxy) Addr() string {
	return p.ln.Addr().String()
}

func (p *wave59PGProxy) Close() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
		_ = p.ln.Close()
		p.mu.Lock()
		for c := range p.conns {
			_ = c.Close()
		}
		p.mu.Unlock()
		p.wg.Wait()
	})
}

func (p *wave59PGProxy) WaitAllClientsClosed(timeout time.Duration) (int32, int32, bool) {
	deadline := time.Now().Add(timeout)
	for {
		acc := p.accepted.Load()
		act := p.activeClients.Load()
		if acc > 0 && act == 0 {
			return acc, act, true
		}
		if time.Now().After(deadline) {
			return acc, act, false
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// =============================================================================
// Sub-scope A (RED on Phase A -> GREEN on Phase B): Startup DB Connect / Ping 5s Budget
// =============================================================================

func TestWave59CF0215_StartupPingBoundedOnStalledHandshake(t *testing.T) {
	stalled := wave59StartStalledPGListener(t)
	mainPort := wave59FreeLoopbackPort(t)
	opsPort := wave59FreeLoopbackPort(t)
	opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

	// No connect_timeout in DSN (matches docker-compose.yml / docker-compose.prod.yml;
	// pgxpool driver fallback is 2 minutes when context has no deadline).
	dsn := fmt.Sprintf("postgres://w59_app:synthetic@%s/w59_stalled?sslmode=disable", stalled.Addr())

	res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
		"ENVIRONMENT":  "development",
		"JWT_SECRET":   wave59ValidSecret,
		"DATABASE_URL": dsn,
		"PORT":         strconv.Itoa(mainPort),
		"OPS_ADDR":     opsAddr,
	})

	t.Logf("observed subprocess elapsed=%v watchdogExceeded=%v exit=%d", res.Elapsed, res.WatchdogExceeded, res.ExitCode)
	if res.WatchdogExceeded {
		t.Fatalf("startup DB connect/Ping exceeded 10s outer watchdog (unbounded vs 5s startup budget), elapsed=%v\nstdout:\n%s\nstderr:\n%s",
			res.Elapsed, res.Stdout, res.Stderr)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
		t.Fatalf("expected clean run() return with defer execution, exit=%d\nstdout:\n%s\nstderr:\n%s",
			res.ExitCode, res.Stdout, res.Stderr)
	}

	runElapsed := wave59ParseElapsedMs(t, res.Stderr)
	t.Logf("observed run() elapsed=%v (target budget=5s, tolerance window=4.5s..7.5s)", runElapsed)
	if runElapsed < 4500*time.Millisecond || runElapsed > 7500*time.Millisecond {
		t.Fatalf("expected startup connect/Ping timeout around 5s [4.5s, 7.5s], got %v", runElapsed)
	}

	runErr, ok := wave59ExtractMarker(res.Stderr, wave59RunErrPrefix)
	if !ok || !strings.Contains(runErr, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected context deadline exceeded in run() error, ok=%v err=%q\nstdout:\n%s", ok, runErr, res.Stdout)
	}

	logs := wave59ParseJSONLogs(res.Stdout)
	if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
		t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
	}
	if wave59HasLogMsg(logs, "", "database schema is not ready; migration required") || wave59HasLogMsg(logs, "", "yreader backend listening") {
		t.Fatalf("startup continued past ping failure:\n%s", res.Stdout)
	}

	acc, act, closed := stalled.WaitAllClientsClosed(2 * time.Second)
	if !closed {
		t.Fatalf("expected defer pool.Close() to close stalled loopback TCP sockets, accepted=%d active=%d", acc, act)
	}
	wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
	wave59AssertPortNotListening(t, opsAddr)
}

func TestWave59CF0215_StartupPingBoundedWithLargerDSNConnectTimeout(t *testing.T) {
	stalled := wave59StartStalledPGListener(t)
	mainPort := wave59FreeLoopbackPort(t)
	opsPort := wave59FreeLoopbackPort(t)
	opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

	dsn := fmt.Sprintf("postgres://w59_app:synthetic@%s/w59_stalled_ct30?sslmode=disable&connect_timeout=30", stalled.Addr())

	res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
		"ENVIRONMENT":  "development",
		"JWT_SECRET":   wave59ValidSecret,
		"DATABASE_URL": dsn,
		"PORT":         strconv.Itoa(mainPort),
		"OPS_ADDR":     opsAddr,
	})

	t.Logf("observed subprocess elapsed=%v watchdogExceeded=%v exit=%d", res.Elapsed, res.WatchdogExceeded, res.ExitCode)
	if res.WatchdogExceeded {
		t.Fatalf("startup DB connect/Ping with connect_timeout=30 exceeded 10s outer watchdog, elapsed=%v\nstdout:\n%s\nstderr:\n%s",
			res.Elapsed, res.Stdout, res.Stderr)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
		t.Fatalf("expected clean run() return with defer execution, exit=%d\nstdout:\n%s\nstderr:\n%s",
			res.ExitCode, res.Stdout, res.Stderr)
	}

	runElapsed := wave59ParseElapsedMs(t, res.Stderr)
	t.Logf("observed run() elapsed=%v (connect_timeout=30 capped by 5s startup budget)", runElapsed)
	if runElapsed < 4500*time.Millisecond || runElapsed > 7500*time.Millisecond {
		t.Fatalf("expected startup timeout around 5s [4.5s, 7.5s], got %v", runElapsed)
	}

	runErr, ok := wave59ExtractMarker(res.Stderr, wave59RunErrPrefix)
	if !ok || !strings.Contains(runErr, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected context deadline exceeded in run() error, ok=%v err=%q", ok, runErr)
	}
	logs := wave59ParseJSONLogs(res.Stdout)
	if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
		t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
	}

	acc, act, closed := stalled.WaitAllClientsClosed(2 * time.Second)
	if !closed {
		t.Fatalf("expected stalled TCP socket closed by defer pool.Close(), accepted=%d active=%d", acc, act)
	}
	wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
	wave59AssertPortNotListening(t, opsAddr)
}

func TestWave59CF0215_StartupMinConnsAndPingBoundedAndCleaned(t *testing.T) {
	stalled := wave59StartStalledPGListener(t)
	mainPort := wave59FreeLoopbackPort(t)
	opsPort := wave59FreeLoopbackPort(t)
	opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

	// pool_min_conns=2 triggers pgxpool.New's background createIdleResources(ctx, 2)
	// which calls puddle.CreateResource(ctx) directly; without passing bounded dbCtx
	// to pgxpool.New AND canceling dbCtx before pool.Close(), pool.Close() would wait
	// on destructWG for 2 minutes.
	dsn := fmt.Sprintf("postgres://w59_app:synthetic@%s/w59_minconns?sslmode=disable&pool_min_conns=2", stalled.Addr())

	res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
		"ENVIRONMENT":  "development",
		"JWT_SECRET":   wave59ValidSecret,
		"DATABASE_URL": dsn,
		"PORT":         strconv.Itoa(mainPort),
		"OPS_ADDR":     opsAddr,
	})

	t.Logf("observed subprocess elapsed=%v watchdogExceeded=%v exit=%d", res.Elapsed, res.WatchdogExceeded, res.ExitCode)
	if res.WatchdogExceeded {
		t.Fatalf("startup with pool_min_conns=2 exceeded 10s outer watchdog, elapsed=%v\nstdout:\n%s\nstderr:\n%s",
			res.Elapsed, res.Stdout, res.Stderr)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
		t.Fatalf("expected clean run() return with defer execution, exit=%d\nstdout:\n%s\nstderr:\n%s",
			res.ExitCode, res.Stdout, res.Stderr)
	}

	runElapsed := wave59ParseElapsedMs(t, res.Stderr)
	t.Logf("observed run() elapsed=%v (pool_min_conns=2 startup + pool.Close cleanup)", runElapsed)
	if runElapsed < 4500*time.Millisecond || runElapsed > 7500*time.Millisecond {
		t.Fatalf("expected startup + pool.Close() completion around 5s [4.5s, 7.5s], got %v", runElapsed)
	}

	runErr, ok := wave59ExtractMarker(res.Stderr, wave59RunErrPrefix)
	if !ok || !strings.Contains(runErr, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected context deadline exceeded in run() error, ok=%v err=%q", ok, runErr)
	}
	acc, act, closed := stalled.WaitAllClientsClosed(2 * time.Second)
	if !closed {
		t.Fatalf("expected all stalled min_conns sockets closed after pool.Close(), accepted=%d active=%d", acc, act)
	}
	wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
	wave59AssertPortNotListening(t, opsAddr)
}

func TestWave59CF0215_PostHandshakePingStallBoundedEvenWithConnectTimeout(t *testing.T) {
	realDSN := wave59RequireTestDB(t)
	u, err := url.Parse(realDSN)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	proxy := wave59StartRealPGProxy(t, u.Host, "stall_ping", 0)
	appName := "w59_cf0215_post_handshake_ping_stall"

	// connect_timeout=2 succeeds during real PG SCRAM handshake (~ms);
	// pgxpool.Config.PingTimeout defaults to 0 (no driver timeout), so after handshake
	// pool.Ping(context.Background()) hangs indefinitely unless bounded by startup ctx.
	proxiedDSN := wave59MutateDSN(t, realDSN, func(pu *url.URL, q url.Values) {
		pu.Host = proxy.Addr()
		q.Set("sslmode", "disable")
		q.Set("connect_timeout", "2")
		q.Set("application_name", appName)
	})

	mainPort := wave59FreeLoopbackPort(t)
	opsPort := wave59FreeLoopbackPort(t)
	opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

	res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
		"ENVIRONMENT":       "development",
		"JWT_SECRET":        wave59ValidSecret,
		"DATABASE_URL":      proxiedDSN,
		"PORT":              strconv.Itoa(mainPort),
		"OPS_ADDR":          opsAddr,
		wave59ObserveDSNEnv: realDSN,
		wave59AppNameEnv:    appName,
	})

	t.Logf("observed subprocess elapsed=%v watchdogExceeded=%v pingIntercepted=%v exit=%d",
		res.Elapsed, res.WatchdogExceeded, proxy.pingIntercepted.Load(), res.ExitCode)
	if !proxy.pingIntercepted.Load() {
		t.Fatalf("expected loopback proxy to observe real post-handshake '-- ping' query\nstdout:\n%s\nstderr:\n%s",
			res.Stdout, res.Stderr)
	}
	if res.WatchdogExceeded {
		t.Fatalf("post-handshake pool.Ping exceeded 10s outer watchdog despite connect_timeout=2 (driver has zero PingTimeout), elapsed=%v\nstdout:\n%s\nstderr:\n%s",
			res.Elapsed, res.Stdout, res.Stderr)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
		t.Fatalf("expected clean run() return with defer execution, exit=%d\nstdout:\n%s\nstderr:\n%s",
			res.ExitCode, res.Stdout, res.Stderr)
	}

	runElapsed := wave59ParseElapsedMs(t, res.Stderr)
	t.Logf("observed post-handshake ping stall run() elapsed=%v (target=5s)", runElapsed)
	if runElapsed < 4500*time.Millisecond || runElapsed > 7500*time.Millisecond {
		t.Fatalf("expected post-handshake ping timeout around 5s [4.5s, 7.5s], got %v", runElapsed)
	}

	runErr, ok := wave59ExtractMarker(res.Stderr, wave59RunErrPrefix)
	if !ok || !strings.Contains(runErr, context.DeadlineExceeded.Error()) {
		t.Fatalf("expected context deadline exceeded in run() error, ok=%v err=%q", ok, runErr)
	}

	logs := wave59ParseJSONLogs(res.Stdout)
	if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
		t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
	}
	acc, act, closed := proxy.WaitAllClientsClosed(2 * time.Second)
	if !closed {
		t.Fatalf("expected proxy client connection closed on pool.Close(), accepted=%d active=%d", acc, act)
	}
	activeStr, hasActive := wave59ExtractMarker(res.Stderr, wave59PGActivePrefix)
	if !hasActive || activeStr != "0" {
		t.Fatalf("expected 0 active PG sessions for %s after pool.Close(), got active=%q (present=%v)\nstderr:\n%s",
			appName, activeStr, hasActive, res.Stderr)
	}
	wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
	wave59AssertPortNotListening(t, opsAddr)
}

func TestWave59CF0215_MainExits1WithinStartupBudgetOnStalledDB(t *testing.T) {
	stalled := wave59StartStalledPGListener(t)
	mainPort := wave59FreeLoopbackPort(t)
	opsPort := wave59FreeLoopbackPort(t)
	opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

	dsn := fmt.Sprintf("postgres://w59_app:synthetic@%s/w59_main_stalled?sslmode=disable", stalled.Addr())
	res := wave59RunSubprocess(t, "main", 10*time.Second, map[string]string{
		"ENVIRONMENT":  "development",
		"JWT_SECRET":   wave59ValidSecret,
		"DATABASE_URL": dsn,
		"PORT":         strconv.Itoa(mainPort),
		"OPS_ADDR":     opsAddr,
	})

	t.Logf("observed main() subprocess elapsed=%v watchdogExceeded=%v exit=%d", res.Elapsed, res.WatchdogExceeded, res.ExitCode)
	if res.WatchdogExceeded {
		t.Fatalf("main() exceeded 10s outer watchdog on stalled DB startup, elapsed=%v\nstdout:\n%s\nstderr:\n%s",
			res.Elapsed, res.Stdout, res.Stderr)
	}
	if res.ExitCode != 1 {
		t.Fatalf("expected main() exit code 1, got %d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
	}
	if res.Elapsed < 4500*time.Millisecond || res.Elapsed > 8500*time.Millisecond {
		t.Fatalf("expected main() exit around 5s startup budget [4.5s, 8.5s], got %v", res.Elapsed)
	}

	logs := wave59ParseJSONLogs(res.Stdout)
	if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
		t.Fatalf("expected ERROR 'ping postgres' log from main(), stdout:\n%s", res.Stdout)
	}
	if wave59HasLogMsg(logs, "", "yreader backend listening") {
		t.Fatalf("main() unexpectedly reached listening state:\n%s", res.Stdout)
	}
	acc, act, closed := stalled.WaitAllClientsClosed(2 * time.Second)
	if !closed {
		t.Fatalf("expected TCP connection closed on main() exit, accepted=%d active=%d", acc, act)
	}
	wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
	wave59AssertPortNotListening(t, opsAddr)
}

// =============================================================================
// Positive Controls, Fast-Failure Controls, and Read-Only Contract Observation
// =============================================================================

func TestWave59CF0215_NormalRealPGStartupProceedsPastPingAndCleansPool(t *testing.T) {
	realDSN := wave59RequireTestDB(t)

	t.Run("direct_real_pg_passes_ping_and_schema", func(t *testing.T) {
		appName := "w59_cf0215_normal_direct"
		dsn := wave59MutateDSN(t, realDSN, func(_ *url.URL, q url.Values) {
			q.Set("application_name", appName)
		})
		res := wave59RunSubprocess(t, "run", 20*time.Second, map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave59ValidSecret,
			"DATABASE_URL":      dsn,
			"REDIS_URL":         wave59PostDBGuard,
			wave59ObserveDSNEnv: realDSN,
			wave59AppNameEnv:    appName,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected normal startup failure: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		runElapsed := wave59ParseElapsedMs(t, res.Stderr)
		t.Logf("direct real PG startup to post-DB guard elapsed=%v", runElapsed)

		logs := wave59ParseJSONLogs(res.Stdout)
		if wave59HasLogMsg(logs, "ERROR", "connect postgres") || wave59HasLogMsg(logs, "ERROR", "ping postgres") || wave59HasLogMsg(logs, "ERROR", "database schema is not ready; migration required") {
			t.Fatalf("unexpected DB/schema error on healthy real PG:\n%s", res.Stdout)
		}
		if !wave59HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected startup to pass Ping + CheckSchema + Keyring + Seed and reach controlled post-DB guard:\n%s", res.Stdout)
		}
		activeStr, hasActive := wave59ExtractMarker(res.Stderr, wave59PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected 0 active PG sessions after pool.Close(), got active=%q (present=%v)", activeStr, hasActive)
		}
	})

	t.Run("real_pg_with_explicit_pool_max_conns_passes", func(t *testing.T) {
		appName := "w59_cf0215_explicit_pool_max"
		dsn := wave59MutateDSN(t, realDSN, func(_ *url.URL, q url.Values) {
			q.Set("application_name", appName)
			q.Set("pool_max_conns", "6")
		})
		res := wave59RunSubprocess(t, "run", 20*time.Second, map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave59ValidSecret,
			"DATABASE_URL":      dsn,
			"REDIS_URL":         wave59PostDBGuard,
			wave59ObserveDSNEnv: realDSN,
			wave59AppNameEnv:    appName,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure with pool_max_conns=6: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected startup with pool_max_conns=6 to pass DB/schema and reach controlled post-DB guard:\n%s", res.Stdout)
		}
		activeStr, hasActive := wave59ExtractMarker(res.Stderr, wave59PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected 0 active PG sessions after pool.Close(), got active=%q (present=%v)", activeStr, hasActive)
		}
	})

	t.Run("delayed_real_pg_within_budget_passes", func(t *testing.T) {
		u, err := url.Parse(realDSN)
		if err != nil {
			t.Fatalf("parse TEST_DATABASE_URL: %v", err)
		}
		proxy := wave59StartRealPGProxy(t, u.Host, "delay_handshake", 1200*time.Millisecond)
		appName := "w59_cf0215_delayed_within_budget"
		proxiedDSN := wave59MutateDSN(t, realDSN, func(pu *url.URL, q url.Values) {
			pu.Host = proxy.Addr()
			q.Set("sslmode", "disable")
			q.Set("application_name", appName)
		})

		res := wave59RunSubprocess(t, "run", 20*time.Second, map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave59ValidSecret,
			"DATABASE_URL":      proxiedDSN,
			"REDIS_URL":         wave59PostDBGuard,
			wave59ObserveDSNEnv: realDSN,
			wave59AppNameEnv:    appName,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure for 1.2s delayed healthy PG: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		runElapsed := wave59ParseElapsedMs(t, res.Stderr)
		t.Logf("delayed real PG (1.2s handshake) startup to post-DB guard elapsed=%v", runElapsed)
		if runElapsed < 1100*time.Millisecond || runElapsed >= 5000*time.Millisecond {
			t.Fatalf("expected 1.2s delayed startup to complete within [1.1s, 5.0s), got %v", runElapsed)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected 1.2s delayed PG startup to pass Ping + CheckSchema and reach post-DB guard:\n%s", res.Stdout)
		}
		activeStr, hasActive := wave59ExtractMarker(res.Stderr, wave59PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected 0 active PG sessions after pool.Close(), got active=%q (present=%v)", activeStr, hasActive)
		}
	})
}

func TestWave59CF0215_FastFailureControlsPreserveErrors(t *testing.T) {
	realDSN := wave59RequireTestDB(t)

	t.Run("shorter_dsn_connect_timeout_still_honored", func(t *testing.T) {
		stalled := wave59StartStalledPGListener(t)
		dsn := fmt.Sprintf("postgres://w59_app:synthetic@%s/w59_ct2?sslmode=disable&connect_timeout=2", stalled.Addr())
		res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave59ValidSecret,
			"DATABASE_URL": dsn,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure for connect_timeout=2: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		runElapsed := wave59ParseElapsedMs(t, res.Stderr)
		t.Logf("shorter DSN connect_timeout=2 observed run() elapsed=%v", runElapsed)
		if runElapsed < 1500*time.Millisecond || runElapsed > 4200*time.Millisecond {
			t.Fatalf("expected shorter connect_timeout=2 to fail within [1.5s, 4.2s], got %v", runElapsed)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
			t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
		}
		acc, act, closed := stalled.WaitAllClientsClosed(2 * time.Second)
		if !closed {
			t.Fatalf("expected stalled TCP socket closed, accepted=%d active=%d", acc, act)
		}
	})

	t.Run("unreachable_closed_port_fails_promptly", func(t *testing.T) {
		closedPort := wave59FreeLoopbackPort(t)
		mainPort := wave59FreeLoopbackPort(t)
		opsPort := wave59FreeLoopbackPort(t)
		opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)
		dsn := fmt.Sprintf("postgres://w59_app:synthetic@127.0.0.1:%d/w59_closed?sslmode=disable", closedPort)

		res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave59ValidSecret,
			"DATABASE_URL": dsn,
			"PORT":         strconv.Itoa(mainPort),
			"OPS_ADDR":     opsAddr,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure for closed port: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		runElapsed := wave59ParseElapsedMs(t, res.Stderr)
		t.Logf("unreachable closed port observed run() elapsed=%v", runElapsed)
		if runElapsed > 4000*time.Millisecond {
			t.Fatalf("expected closed loopback port to fail promptly (<4s), got %v", runElapsed)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
			t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
		}
		wave59AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
		wave59AssertPortNotListening(t, opsAddr)
	})

	t.Run("auth_failure_real_pg_preserves_sqlstate", func(t *testing.T) {
		badAuthDSN := wave59MutateDSN(t, realDSN, func(u *url.URL, _ url.Values) {
			user := ""
			if u.User != nil {
				user = u.User.Username()
			}
			u.User = url.UserPassword(user, "definitely-wrong-w59-password")
		})
		res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave59ValidSecret,
			"DATABASE_URL": badAuthDSN,
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure for bad auth: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		runElapsed := wave59ParseElapsedMs(t, res.Stderr)
		t.Logf("real PG auth failure observed run() elapsed=%v", runElapsed)
		if runElapsed > 4000*time.Millisecond {
			t.Fatalf("expected auth failure to fail promptly (<4s), got %v", runElapsed)
		}
		runErr, ok := wave59ExtractMarker(res.Stderr, wave59RunErrPrefix)
		if !ok || (!strings.Contains(runErr, "28P01") && !strings.Contains(strings.ToLower(runErr), "password authentication failed")) {
			t.Fatalf("expected original PostgreSQL 28P01 auth error preserved, ok=%v err=%q", ok, runErr)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "ping postgres") {
			t.Fatalf("expected ERROR 'ping postgres' log, stdout:\n%s", res.Stdout)
		}
	})

	t.Run("invalid_dsn_fails_at_connect_postgres", func(t *testing.T) {
		res := wave59RunSubprocess(t, "run", 10*time.Second, map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave59ValidSecret,
			"DATABASE_URL": "://bad-dsn",
		})
		if res.WatchdogExceeded || res.ExitCode != 0 || !strings.Contains(res.Stderr, wave59DeferMarker) {
			t.Fatalf("unexpected failure for invalid DSN: watchdog=%v exit=%d\nstdout:\n%s\nstderr:\n%s",
				res.WatchdogExceeded, res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave59ParseJSONLogs(res.Stdout)
		if !wave59HasLogMsg(logs, "ERROR", "connect postgres") {
			t.Fatalf("expected ERROR 'connect postgres' log, stdout:\n%s", res.Stdout)
		}
	})
}

func TestWave59CF0215_DriverAndPoolCapacityContractObservation(t *testing.T) {
	baseDSN := "postgres://w59_app:synthetic@127.0.0.1:15459/w59_contract?sslmode=disable"
	cfgDefault, err := pgxpool.ParseConfig(baseDSN)
	if err != nil {
		t.Fatalf("ParseConfig default: %v", err)
	}
	expectedDefaultMaxConns := int32(4)
	if cpu := int32(runtime.NumCPU()); cpu > expectedDefaultMaxConns {
		expectedDefaultMaxConns = cpu
	}
	if cfgDefault.MaxConns != expectedDefaultMaxConns {
		t.Fatalf("expected pgxpool default MaxConns=max(4, NumCPU=%d)=%d, got %d",
			runtime.NumCPU(), expectedDefaultMaxConns, cfgDefault.MaxConns)
	}
	if cfgDefault.ConnConfig.ConnectTimeout != 0 {
		t.Fatalf("expected ParseConfig default ConnectTimeout=0 (pgxpool constructor fallback=2m), got %v",
			cfgDefault.ConnConfig.ConnectTimeout)
	}
	if cfgDefault.PingTimeout != 0 {
		t.Fatalf("expected ParseConfig default PingTimeout=0 (no driver ping timeout), got %v",
			cfgDefault.PingTimeout)
	}

	cfgExplicit, err := pgxpool.ParseConfig(baseDSN + "&pool_max_conns=12&connect_timeout=2")
	if err != nil {
		t.Fatalf("ParseConfig explicit: %v", err)
	}
	if cfgExplicit.MaxConns != 12 {
		t.Fatalf("expected explicit DSN pool_max_conns=12 honored, got %d", cfgExplicit.MaxConns)
	}
	if cfgExplicit.ConnConfig.ConnectTimeout != 2*time.Second {
		t.Fatalf("expected explicit DSN connect_timeout=2 parsed as 2s, got %v", cfgExplicit.ConnConfig.ConnectTimeout)
	}
	if _, err := pgxpool.ParseConfig(baseDSN + "&pool_max_conns=0"); err == nil {
		t.Fatalf("expected pool_max_conns=0 to be rejected by pgxpool.ParseConfig")
	}

	t.Logf("contract observation: runtime.NumCPU()=%d, pgxpool default MaxConns=%d, explicit DSN pool_max_conns=12 -> %d, default ConnectTimeout=%v (constructor fallback=2m), default PingTimeout=%v, WorkerPool fixed capacity=4",
		runtime.NumCPU(), cfgDefault.MaxConns, cfgExplicit.MaxConns, cfgDefault.ConnConfig.ConnectTimeout, cfgDefault.PingTimeout)
}
