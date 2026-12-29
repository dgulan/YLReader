//go:build integration

package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestV2IsolatedDatabaseLifecycle(t *testing.T) {
	dir := os.Getenv("YLREADER_B_V2_TEST_SOCKET")
	if dir == "" {
		t.Skip("requires the R1-descended stage B private PostgreSQL instance")
	}
	info, err := os.Stat(dir)
	if err != nil || dir != filepath.Clean(dir) || !strings.HasPrefix(dir, "/tmp/ylb-v2.") || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatal("refusing a non-private stage B socket directory")
	}
	port, err := strconv.Atoi(os.Getenv("YLREADER_B_V2_TEST_PORT"))
	if err != nil || port < 54000 || port > 55999 {
		t.Fatal("refusing invalid test socket port")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	pool := func(db, user string) *pgxpool.Pool {
		cfg, err := pgxpool.ParseConfig("host=" + dir + " port=" + strconv.Itoa(port) + " dbname=" + db + " user=" + user + " sslmode=disable connect_timeout=3")
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ConnConfig.Host != dir || cfg.ConnConfig.Database != db || cfg.ConnConfig.User != user || len(cfg.ConnConfig.Fallbacks) != 0 {
			t.Fatal("parsed target escaped scope")
		}
		p, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	admin := pool("postgres", "wongcan")
	var addr, socket string
	if err := admin.QueryRow(ctx, "SELECT COALESCE(inet_server_addr()::text,''),current_setting('unix_socket_directories')").Scan(&addr, &socket); err != nil || addr != "" || socket != dir {
		t.Fatalf("private server identity mismatch: %v", err)
	}
	exec := func(p *pgxpool.Pool, q string, args ...any) {
		t.Helper()
		if _, err := p.Exec(ctx, q, args...); err != nil {
			t.Fatalf("setup or legal mutation: %v", err)
		}
	}
	fresh := func(s string) (*pgxpool.Pool, *pgxpool.Pool) {
		n := "ylb_" + s
		exec(admin, "CREATE DATABASE "+pgx.Identifier{n}.Sanitize()+" OWNER ylreader_migrator")
		exec(admin, "REVOKE TEMPORARY,CREATE ON DATABASE "+pgx.Identifier{n}.Sanitize()+" FROM PUBLIC")
		return pool(n, "ylreader_migrator"), pool(n, "ylreader_app")
	}
	gui, guiApp := fresh("gui")
	checkACL := func(db *pgxpool.Pool, want bool) {
		t.Helper()
		var column, table bool
		err := db.QueryRow(ctx, "SELECT has_column_privilege('public.users','username','UPDATE'),has_table_privilege('public.users','UPDATE')").Scan(&column, &table)
		if err != nil || column != want || table {
			t.Fatalf("username ACL=%t table=%t want column=%t: %v", column, table, want, err)
		}
	}
	if err := UpV2WithFreshUsernameACL(ctx, gui); err != nil {
		t.Fatal(err)
	}
	checkACL(guiApp, true)
	exec(gui, "REVOKE UPDATE (username) ON public.users FROM ylreader_app")
	if err := UpV2WithFreshUsernameACL(ctx, gui); err != nil {
		t.Fatal(err)
	}
	checkACL(guiApp, false)
	m, a := fresh("good")
	if _, err = CheckV2(ctx, a); err == nil {
		t.Fatal("uninitialized database became ready")
	}
	var wg sync.WaitGroup
	out := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); out <- UpV2(ctx, m) }()
	}
	wg.Wait()
	close(out)
	for err := range out {
		if err != nil {
			t.Fatal(err)
		}
	}
	checkACL(a, false)
	first, err := CheckV2(ctx, a)
	if err != nil || first.InstanceID == "" {
		t.Fatalf("app readiness: %v", err)
	}
	if err = UpV2(ctx, m); err != nil {
		t.Fatal(err)
	}
	second, err := CheckV2(ctx, a)
	if err != nil || second != first {
		t.Fatalf("reapply changed identity: %v", err)
	}
	t.Log("private fresh init, concurrent init and idempotent reapply: passed")
	for _, q := range []string{"CREATE TABLE public.denied(x int)", "CREATE TEMP TABLE denied(x int)",
		"UPDATE public.schema_migrations SET checksum='bad'", "UPDATE public.product_database_identity SET restore_pending=true",
		"ALTER TABLE public.browser_sessions ADD COLUMN denied int"} {
		if _, err := a.Exec(ctx, q); err == nil {
			t.Fatalf("application unexpectedly allowed: %s", q)
		}
	}
	if err := UpV2(ctx, a); err == nil {
		t.Fatal("application role could invoke migration")
	}
	exec(m, "UPDATE public.product_database_identity SET restore_pending=true")
	if _, err = CheckV2(ctx, a); err == nil {
		t.Fatal("restore pending reported ready")
	}
	if err = UpV2(ctx, m); err == nil {
		t.Fatal("migration continued during restore")
	}
	exec(m, "UPDATE public.product_database_identity SET restore_pending=false")
	t.Log("app least privilege and restore-pending fencing: passed")

	// CF-0068 / CF-0129: uses separate database connections and commits;
	// this verifies the trigger/CAS behavior, not an HTTP or repository claim.
	editor, err := a.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer editor.Release()
	maint, err := a.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer maint.Release()
	var u, b, src string
	var bv, sv int64
	for _, q := range []struct {
		sql  string
		args []any
		dest []any
	}{
		{"INSERT INTO users(username,password_hash) VALUES('only_fixture','not-a-password') RETURNING id::text", nil, []any{&u}},
	} {
		if err = editor.QueryRow(ctx, q.sql, q.args...).Scan(q.dest...); err != nil {
			t.Fatal(err)
		}
	}
	if err = editor.QueryRow(ctx, "INSERT INTO books(user_id,name,normalized_name) VALUES($1,'Book','book') RETURNING id::text,version", u).Scan(&b, &bv); err != nil {
		t.Fatal(err)
	}
	if err = editor.QueryRow(ctx, "INSERT INTO book_sources(user_id,book_source_url,book_source_name) VALUES($1,'https://fixture.invalid','Source') RETURNING id::text,version", u).Scan(&src, &sv); err != nil {
		t.Fatal(err)
	}
	if _, err = maint.Exec(ctx, "UPDATE books SET last_read_at=now(),total_chapters=3,latest_chapter_title='3',cover_url='/fixture' WHERE id=$1 AND user_id=$2", b, u); err != nil {
		t.Fatal(err)
	}
	if _, err = maint.Exec(ctx, "UPDATE book_sources SET failure_count=4,last_checked_at=now(),respond_time=8,last_success_at=now() WHERE id=$1 AND user_id=$2", src, u); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sql, id string
		v       int64
	}{
		{"UPDATE books SET name='Renamed' WHERE id=$1 AND user_id=$2 AND version=$3", b, bv},
		{"UPDATE book_sources SET book_source_name='Renamed' WHERE id=$1 AND user_id=$2 AND version=$3", src, sv},
	} {
		tag, err := editor.Exec(ctx, c.sql, c.id, u, c.v)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("valid edit after telemetry: %s %v", tag, err)
		}
		tag, err = maint.Exec(ctx, c.sql, c.id, u, c.v)
		if err != nil || tag.RowsAffected() != 0 {
			t.Fatalf("stale edit was not rejected: %s %v", tag, err)
		}
	}
	t.Log("CF-0068/0129 two connections: maintenance no conflict; actual edits invalidate stale CAS")

	missing := append(v2Steps(), v2Step{"next_fixture", "CREATE TABLE public.next_fixture(x int);"})
	if _, err = checkV2(ctx, a, missing); err == nil {
		t.Fatal("new app accepted missing migration")
	}
	if err = runV2(ctx, m, missing, "1s"); err != nil {
		t.Fatal(err)
	}
	if _, err = checkV2(ctx, a, missing); err != nil {
		t.Fatal(err)
	}
	if _, err = CheckV2(ctx, a); err == nil {
		t.Fatal("old app accepted future ledger")
	}
	exec(m, "UPDATE public.schema_migrations SET checksum='changed' WHERE version=1")
	if err = runV2(ctx, m, missing, "1s"); err == nil {
		t.Fatal("digest drift accepted")
	}
	exec(m, "DELETE FROM public.schema_migrations WHERE version=1")
	if err = runV2(ctx, m, missing, "1s"); err == nil {
		t.Fatal("version gap accepted")
	}
	t.Log("future increment, previous app refusal, drift and version gap: passed")

	bad, badApp := fresh("rollback")
	steps := append(v2Steps(), v2Step{"failure_fixture", "CREATE TABLE public.bad_fixture(x int); SELECT 1/0;"})
	if err = runV2(ctx, bad, steps, "1s"); err == nil {
		t.Fatal("unexpected success")
	}
	var removed bool
	if err = bad.QueryRow(ctx, "SELECT to_regclass('public.browser_sessions') IS NULL AND to_regclass('public.bad_fixture') IS NULL AND to_regclass('public.schema_migrations') IS NULL").Scan(&removed); err != nil || !removed {
		t.Fatalf("rollback left partial DDL: %v", err)
	}
	if _, err = CheckV2(ctx, badApp); err == nil {
		t.Fatal("partial target reported ready")
	}
	tx, err := bad.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7931461250613)"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = runV2(ctx, bad, v2Steps(), "120ms")
	if err == nil || !strings.Contains(err.Error(), "v2 migration lock") || time.Since(start) > 3*time.Second {
		t.Fatalf("lock wait not bounded: %v", err)
	}
	if err = tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal(err)
	}
	t.Log("injected failing step rollback and bounded lock contention: passed")

	old, _ := fresh("v1")
	exec(old, "CREATE TABLE public.schema_migrations (version bigint PRIMARY KEY, name text NOT NULL, checksum char(64) NOT NULL); INSERT INTO public.schema_migrations(version,name,checksum) VALUES(1,'baseline_v1_5',repeat('a',64)); CREATE TABLE public.users(username text PRIMARY KEY, password_hash text NOT NULL)")
	exec(old, "INSERT INTO users(username,password_hash) VALUES('preserve','synthetic')")
	if err = UpV2(ctx, old); err == nil {
		t.Fatal("v1 target adopted")
	}
	var n int
	if err = old.QueryRow(ctx, "SELECT count(*) FROM users WHERE username='preserve'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("old data not preserved: %v", err)
	}
	unknown, _ := fresh("unknown")
	exec(unknown, "CREATE TABLE public.foreign_business_fixture(x int); INSERT INTO public.foreign_business_fixture VALUES(7)")
	if err = UpV2(ctx, unknown); err == nil {
		t.Fatal("unknown nonempty database adopted")
	}
	if err = unknown.QueryRow(ctx, "SELECT x FROM public.foreign_business_fixture").Scan(&n); err != nil || n != 7 {
		t.Fatalf("unknown data not preserved: %v", err)
	}
	t.Log("v1 and unknown nonempty target refused; existing rows retained")
}
