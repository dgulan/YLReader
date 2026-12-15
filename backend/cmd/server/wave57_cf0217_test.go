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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	wave57HelperEnv      = "WAVE57_CF0217_HELPER"
	wave57ObserveDSNEnv  = "WAVE57_CF0217_OBSERVE_DSN"
	wave57AppNameEnv     = "WAVE57_CF0217_APP_NAME"
	wave57PostSeedGuard  = "invalid-redis-scheme://w57-post-seed-guard"
	wave57DeferMarker    = "WAVE57_DEFER_EXECUTED"
	wave57RunErrPrefix   = "WAVE57_RUN_ERR="
	wave57RunOKMarker    = "WAVE57_RUN_OK"
	wave57PGActivePrefix = "WAVE57_PG_ACTIVE_AFTER_RETURN="
	wave57ValidSecret    = "0123456789abcdef0123456789abcdef"
	wave57ValidHeaderKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
)

// TestWave57CF0217HelperRun executes the real production run() inside an isolated
// subprocess so Phase A os.Exit(1) bypasses are captured without terminating go test.
func TestWave57CF0217HelperRun(t *testing.T) {
	if os.Getenv(wave57HelperEnv) != "run" {
		return
	}
	defer fmt.Fprintln(os.Stderr, wave57DeferMarker)

	err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s%v\n", wave57RunErrPrefix, err)
	} else {
		fmt.Fprintln(os.Stderr, wave57RunOKMarker)
	}

	observeDSN := strings.TrimSpace(os.Getenv(wave57ObserveDSNEnv))
	appName := strings.TrimSpace(os.Getenv(wave57AppNameEnv))
	if observeDSN != "" && appName != "" {
		active, qerr := wave57ObserveActiveAppConns(observeDSN, appName)
		if qerr != nil {
			fmt.Fprintf(os.Stderr, "WAVE57_PG_OBSERVE_ERR=%v\n", qerr)
		} else {
			fmt.Fprintf(os.Stderr, "%s%d\n", wave57PGActivePrefix, active)
		}
	}
}

// TestWave57CF0217HelperMain invokes the real top-level main() in a subprocess
// to verify the process exit-code contract directly.
func TestWave57CF0217HelperMain(t *testing.T) {
	if os.Getenv(wave57HelperEnv) != "main" {
		return
	}
	// The helper process is a go test binary; emulate the historical server CLI, not go test flags.
	os.Args = os.Args[:1]
	main()
}

func wave57ObserveActiveAppConns(dsn, appName string) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return -1, err
	}
	defer pool.Close()

	// Allow brief backend teardown window after pool.Close() sends TCP FIN.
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

func wave57WithAppName(t *testing.T, rawDSN, appName string) string {
	t.Helper()
	u, err := url.Parse(rawDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	q := u.Query()
	q.Set("application_name", appName)
	u.RawQuery = q.Encode()
	return u.String()
}

func wave57FreeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free loopback port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func wave57AssertPortNotListening(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("expected %s not to be listening after init failure", addr)
	}
}

type wave57SubprocessResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

func wave57RunSubprocess(t *testing.T, helperMode string, overrides map[string]string) wave57SubprocessResult {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	testName := "^TestWave57CF0217HelperRun$"
	if helperMode == "main" {
		testName = "^TestWave57CF0217HelperMain$"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run="+testName, "-test.count=1")

	// Start from minimal inherited env, stripping all server-related vars to avoid cross-test leakage.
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
		wave57HelperEnv + "=",
		wave57ObserveDSNEnv + "=",
		wave57AppNameEnv + "=",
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
	env = append(env, wave57HelperEnv+"="+helperMode)
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("subprocess exec error: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	}
	return wave57SubprocessResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
	}
}

func wave57ExtractMarker(stderr, prefix string) (string, bool) {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix), true
		}
	}
	return "", false
}

func wave57ParseJSONLogs(stdout string) []map[string]any {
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

func wave57HasLogMsg(logs []map[string]any, level, msg string) bool {
	for _, entry := range logs {
		if entry["msg"] == msg && (level == "" || entry["level"] == level) {
			return true
		}
	}
	return false
}

func wave57RequireTestDB(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	return dsn
}

func wave57ResetUsers(t *testing.T, dsn string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `TRUNCATE TABLE users CASCADE`); err != nil {
		t.Fatalf("truncate users: %v", err)
	}
}

func wave57CountUsers(t *testing.T, dsn string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	defer pool.Close()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatalf("count users: %v", err)
	}
	return n
}

func TestWave57CF0217_SeedUserFailureFailsClosedAndCleansPool(t *testing.T) {
	dsn := wave57RequireTestDB(t)

	t.Run("check_constraint_violation", func(t *testing.T) {
		wave57ResetUsers(t, dsn)
		appName := "w57_cf0217_seed_check_fail"
		mainPort := wave57FreeLoopbackPort(t)
		opsPort := wave57FreeLoopbackPort(t)
		opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave57ValidSecret,
			"DATABASE_URL":      wave57WithAppName(t, dsn, appName),
			"SEED_USERNAME":     strings.Repeat("a", 65), // exceeds CHECK (char_length(username) BETWEEN 1 AND 64)
			"SEED_PASSWORD":     "wave57-seed-password",
			"REDIS_URL":         wave57PostSeedGuard,
			"PORT":              strconv.Itoa(mainPort),
			"OPS_ADDR":          opsAddr,
			wave57ObserveDSNEnv: dsn,
			wave57AppNameEnv:    appName,
		})

		if res.ExitCode != 0 {
			t.Fatalf("run() exited process instead of returning error: exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		if !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("caller defer did not run\nstderr:\n%s", res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok {
			t.Fatalf("expected run() to return error\nstdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
		}
		if !strings.Contains(runErr, "users_username_check") && !strings.Contains(runErr, "23514") {
			t.Fatalf("expected original EnsureSeedUser check-constraint error, got: %q\nstdout:\n%s", runErr, res.Stdout)
		}
		if strings.Contains(strings.ToLower(runErr), "redis") {
			t.Fatalf("run() swallowed EnsureSeedUser error and fell through to Redis step: %q", runErr)
		}

		logs := wave57ParseJSONLogs(res.Stdout)
		if !wave57HasLogMsg(logs, "ERROR", "seed user") {
			t.Fatalf("expected seed user error log, got stdout:\n%s", res.Stdout)
		}
		if wave57HasLogMsg(logs, "", "invalid Redis configuration") || wave57HasLogMsg(logs, "", "yreader backend listening") {
			t.Fatalf("startup continued past EnsureSeedUser failure:\n%s", res.Stdout)
		}

		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected defer pool.Close() to close all PG sessions before exit, got active=%q (present=%v)\nstderr:\n%s", activeStr, hasActive, res.Stderr)
		}
		if got := wave57CountUsers(t, dsn); got != 0 {
			t.Fatalf("expected 0 users after failed seed, got %d", got)
		}
		wave57AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
		wave57AssertPortNotListening(t, opsAddr)
	})

	t.Run("permission_denied_insert", func(t *testing.T) {
		roDSN := strings.TrimSpace(os.Getenv("TEST_SEED_RO_DATABASE_URL"))
		if roDSN == "" {
			t.Skip("TEST_SEED_RO_DATABASE_URL not set")
		}
		wave57ResetUsers(t, dsn)
		appName := "w57_cf0217_seed_perm_fail"
		mainPort := wave57FreeLoopbackPort(t)
		opsPort := wave57FreeLoopbackPort(t)
		opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave57ValidSecret,
			"DATABASE_URL":      wave57WithAppName(t, roDSN, appName),
			"SEED_USERNAME":     "w57_denied_admin",
			"SEED_PASSWORD":     "wave57-seed-password",
			"REDIS_URL":         wave57PostSeedGuard,
			"PORT":              strconv.Itoa(mainPort),
			"OPS_ADDR":          opsAddr,
			wave57ObserveDSNEnv: roDSN,
			wave57AppNameEnv:    appName,
		})

		if res.ExitCode != 0 {
			t.Fatalf("run() exited process instead of returning error: exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		if !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("caller defer did not run\nstderr:\n%s", res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok {
			t.Fatalf("expected run() to return error\nstdout:\n%s\nstderr:\n%s", res.Stdout, res.Stderr)
		}
		if !strings.Contains(strings.ToLower(runErr), "permission denied") && !strings.Contains(runErr, "42501") {
			t.Fatalf("expected original EnsureSeedUser permission denied error, got: %q\nstdout:\n%s", runErr, res.Stdout)
		}

		logs := wave57ParseJSONLogs(res.Stdout)
		if !wave57HasLogMsg(logs, "ERROR", "seed user") {
			t.Fatalf("expected seed user error log, got stdout:\n%s", res.Stdout)
		}
		if wave57HasLogMsg(logs, "", "invalid Redis configuration") || wave57HasLogMsg(logs, "", "yreader backend listening") {
			t.Fatalf("startup continued past EnsureSeedUser failure:\n%s", res.Stdout)
		}

		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected defer pool.Close() to close all PG sessions before exit, got active=%q (present=%v)\nstderr:\n%s", activeStr, hasActive, res.Stderr)
		}
		if got := wave57CountUsers(t, dsn); got != 0 {
			t.Fatalf("expected 0 users after failed seed, got %d", got)
		}
		wave57AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
		wave57AssertPortNotListening(t, opsAddr)
	})
}

func TestWave57CF0217_InitErrorPathsReturnAndRunDefers(t *testing.T) {
	dsn := wave57RequireTestDB(t)

	t.Run("empty_database_url", func(t *testing.T) {
		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave57ValidSecret,
			"DATABASE_URL": "",
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || !strings.Contains(runErr, "DATABASE_URL") {
			t.Fatalf("expected DATABASE_URL error, got ok=%v err=%q", ok, runErr)
		}
	})

	t.Run("invalid_database_url", func(t *testing.T) {
		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave57ValidSecret,
			"DATABASE_URL": "://bad-dsn",
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || runErr == "" {
			t.Fatalf("expected pgxpool.New error, got ok=%v err=%q", ok, runErr)
		}
	})

	t.Run("ping_postgres_unreachable", func(t *testing.T) {
		closedPort := wave57FreeLoopbackPort(t)
		badDSN := fmt.Sprintf("postgres://w57:bad@127.0.0.1:%d/w57?sslmode=disable&connect_timeout=2", closedPort)
		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave57ValidSecret,
			"DATABASE_URL": badDSN,
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || runErr == "" {
			t.Fatalf("expected ping postgres error, got ok=%v err=%q", ok, runErr)
		}
	})

	t.Run("missing_header_key_in_production", func(t *testing.T) {
		appName := "w57_cf0217_keyring_missing"
		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":             "production",
			"JWT_SECRET":              wave57ValidSecret,
			"STORAGE_DIR":             t.TempDir(),
			"YREADER_SANDBOX_SOCKETS": filepath.Join(t.TempDir(), "unused.sock"),
			"DATABASE_URL":            wave57WithAppName(t, dsn, appName),
			wave57ObserveDSNEnv:       dsn,
			wave57AppNameEnv:          appName,
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || (!strings.Contains(runErr, "YREADER_HEADER_KEY") && !strings.Contains(runErr, "no header key")) {
			t.Fatalf("expected missing header key error, got ok=%v err=%q", ok, runErr)
		}
		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected defer pool.Close() to release PG pool before exit, got active=%q (present=%v)\nstderr:\n%s", activeStr, hasActive, res.Stderr)
		}
	})

	t.Run("invalid_header_key_in_env", func(t *testing.T) {
		appName := "w57_cf0217_keyring_invalid"
		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":                "development",
			"JWT_SECRET":                 wave57ValidSecret,
			"DATABASE_URL":               wave57WithAppName(t, dsn, appName),
			"YREADER_HEADER_KEY_primary": "!!!not-valid-base64!!!",
			wave57ObserveDSNEnv:          dsn,
			wave57AppNameEnv:             appName,
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || runErr == "" {
			t.Fatalf("expected keyring load error, got ok=%v err=%q", ok, runErr)
		}
		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected defer pool.Close() to release PG pool before exit, got active=%q (present=%v)\nstderr:\n%s", activeStr, hasActive, res.Stderr)
		}
	})

	t.Run("invalid_storage_dir_regular_file", func(t *testing.T) {
		appName := "w57_cf0217_storage_fail"
		blockingFile := filepath.Join(t.TempDir(), "not-a-directory")
		if err := os.WriteFile(blockingFile, []byte("file"), 0o600); err != nil {
			t.Fatalf("create blocking file: %v", err)
		}
		mainPort := wave57FreeLoopbackPort(t)
		opsPort := wave57FreeLoopbackPort(t)
		opsAddr := fmt.Sprintf("127.0.0.1:%d", opsPort)

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":                "development",
			"JWT_SECRET":                 wave57ValidSecret,
			"DATABASE_URL":               wave57WithAppName(t, dsn, appName),
			"YREADER_HEADER_KEY_primary": wave57ValidHeaderKey,
			"STORAGE_DIR":                blockingFile,
			"PORT":                       strconv.Itoa(mainPort),
			"OPS_ADDR":                   opsAddr,
			wave57ObserveDSNEnv:          dsn,
			wave57AppNameEnv:             appName,
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("expected clean error return with defer execution (no os.Exit), got exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		runErr, ok := wave57ExtractMarker(res.Stderr, wave57RunErrPrefix)
		if !ok || !strings.Contains(runErr, "storage:") {
			t.Fatalf("expected storage init error, got ok=%v err=%q", ok, runErr)
		}
		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected defer pool.Close() to release PG pool before exit, got active=%q (present=%v)\nstderr:\n%s", activeStr, hasActive, res.Stderr)
		}
		wave57AssertPortNotListening(t, fmt.Sprintf("127.0.0.1:%d", mainPort))
		wave57AssertPortNotListening(t, opsAddr)
	})
}

func TestWave57CF0217_SeedUserPositiveControls(t *testing.T) {
	dsn := wave57RequireTestDB(t)

	t.Run("valid_seed_creates_admin_and_proceeds", func(t *testing.T) {
		wave57ResetUsers(t, dsn)
		appName := "w57_cf0217_seed_ok"

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave57ValidSecret,
			"DATABASE_URL":      wave57WithAppName(t, dsn, appName),
			"SEED_USERNAME":     "w57_admin",
			"SEED_PASSWORD":     "wave57-valid-password-123",
			"REDIS_URL":         wave57PostSeedGuard,
			wave57ObserveDSNEnv: dsn,
			wave57AppNameEnv:    appName,
		})
		if res.ExitCode != 0 || !strings.Contains(res.Stderr, wave57DeferMarker) {
			t.Fatalf("unexpected subprocess failure: exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave57ParseJSONLogs(res.Stdout)
		if !wave57HasLogMsg(logs, "INFO", "seed user created") {
			t.Fatalf("expected seed user created log:\n%s", res.Stdout)
		}
		if !wave57HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected startup to proceed past valid seed to post-seed guard:\n%s", res.Stdout)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatalf("connect test db: %v", err)
		}
		defer pool.Close()
		var username, role, hash string
		if err := pool.QueryRow(ctx, `SELECT username, role::text, password_hash FROM users`).Scan(&username, &role, &hash); err != nil {
			t.Fatalf("query seeded user: %v", err)
		}
		if username != "w57_admin" || role != "admin" || !strings.HasPrefix(hash, "$argon2id$") {
			t.Fatalf("unexpected seeded user row: username=%q role=%q hashPrefix=%q", username, role, hash[:min(12, len(hash))])
		}

		activeStr, hasActive := wave57ExtractMarker(res.Stderr, wave57PGActivePrefix)
		if !hasActive || activeStr != "0" {
			t.Fatalf("expected pool cleanup after return, got active=%q (present=%v)", activeStr, hasActive)
		}
	})

	t.Run("existing_user_seed_is_idempotent", func(t *testing.T) {
		if wave57CountUsers(t, dsn) != 1 {
			t.Fatalf("expected 1 existing user from previous subtest")
		}
		appName := "w57_cf0217_seed_idempotent"

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave57ValidSecret,
			"DATABASE_URL":      wave57WithAppName(t, dsn, appName),
			"SEED_USERNAME":     "w57_second_admin",
			"SEED_PASSWORD":     "wave57-valid-password-123",
			"REDIS_URL":         wave57PostSeedGuard,
			wave57ObserveDSNEnv: dsn,
			wave57AppNameEnv:    appName,
		})
		if res.ExitCode != 0 {
			t.Fatalf("unexpected exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave57ParseJSONLogs(res.Stdout)
		if wave57HasLogMsg(logs, "ERROR", "seed user") {
			t.Fatalf("unexpected seed user error on non-empty users table:\n%s", res.Stdout)
		}
		if !wave57HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected startup to proceed past idempotent seed check:\n%s", res.Stdout)
		}
		if got := wave57CountUsers(t, dsn); got != 1 {
			t.Fatalf("expected user count to remain 1, got %d", got)
		}
	})

	t.Run("unset_seed_warns_and_proceeds", func(t *testing.T) {
		wave57ResetUsers(t, dsn)
		appName := "w57_cf0217_seed_unset"

		res := wave57RunSubprocess(t, "run", map[string]string{
			"ENVIRONMENT":       "development",
			"JWT_SECRET":        wave57ValidSecret,
			"DATABASE_URL":      wave57WithAppName(t, dsn, appName),
			"REDIS_URL":         wave57PostSeedGuard,
			wave57ObserveDSNEnv: dsn,
			wave57AppNameEnv:    appName,
		})
		if res.ExitCode != 0 {
			t.Fatalf("unexpected exit=%d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave57ParseJSONLogs(res.Stdout)
		if !wave57HasLogMsg(logs, "WARN", "SEED_USERNAME/SEED_PASSWORD not set; no seed user will be created") {
			t.Fatalf("expected unset seed warning:\n%s", res.Stdout)
		}
		if !wave57HasLogMsg(logs, "ERROR", "invalid Redis configuration") {
			t.Fatalf("expected startup to proceed past unset seed check:\n%s", res.Stdout)
		}
		if got := wave57CountUsers(t, dsn); got != 0 {
			t.Fatalf("expected 0 users when seed vars unset, got %d", got)
		}
	})
}

func TestWave57CF0217_MainTopLevelExitCodeContract(t *testing.T) {
	dsn := wave57RequireTestDB(t)

	t.Run("empty_database_url_exits_1", func(t *testing.T) {
		res := wave57RunSubprocess(t, "main", map[string]string{
			"ENVIRONMENT":  "development",
			"JWT_SECRET":   wave57ValidSecret,
			"DATABASE_URL": "",
		})
		if res.ExitCode != 1 {
			t.Fatalf("expected main() exit code 1, got %d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
	})

	t.Run("missing_production_header_key_exits_1", func(t *testing.T) {
		res := wave57RunSubprocess(t, "main", map[string]string{
			"ENVIRONMENT":             "production",
			"JWT_SECRET":              wave57ValidSecret,
			"STORAGE_DIR":             t.TempDir(),
			"YREADER_SANDBOX_SOCKETS": filepath.Join(t.TempDir(), "unused.sock"),
			"DATABASE_URL":            dsn,
		})
		if res.ExitCode != 1 {
			t.Fatalf("expected main() exit code 1, got %d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
	})

	t.Run("seed_user_failure_exits_1_without_continuing", func(t *testing.T) {
		wave57ResetUsers(t, dsn)
		res := wave57RunSubprocess(t, "main", map[string]string{
			"ENVIRONMENT":   "development",
			"JWT_SECRET":    wave57ValidSecret,
			"DATABASE_URL":  dsn,
			"SEED_USERNAME": strings.Repeat("b", 65),
			"SEED_PASSWORD": "wave57-seed-password",
			"REDIS_URL":     wave57PostSeedGuard,
		})
		if res.ExitCode != 1 {
			t.Fatalf("expected main() exit code 1, got %d\nstdout:\n%s\nstderr:\n%s", res.ExitCode, res.Stdout, res.Stderr)
		}
		logs := wave57ParseJSONLogs(res.Stdout)
		if !wave57HasLogMsg(logs, "ERROR", "seed user") {
			t.Fatalf("expected seed user error log:\n%s", res.Stdout)
		}
		if wave57HasLogMsg(logs, "", "invalid Redis configuration") || wave57HasLogMsg(logs, "", "yreader backend listening") {
			t.Fatalf("main() continued past EnsureSeedUser failure before exiting:\n%s", res.Stdout)
		}
	})
}
