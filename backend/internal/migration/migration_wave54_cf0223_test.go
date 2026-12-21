package migration

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type stubRows struct {
	values      [][]any
	idx         int
	closed      bool
	errBefore   error
	errOnClose  error
	scanErr     error
	errActive   error
}

func (r *stubRows) Close() {
	r.closed = true
	if r.errOnClose != nil {
		r.errActive = r.errOnClose
	}
}
func (r *stubRows) Err() error {
	if r.errActive != nil {
		return r.errActive
	}
	return r.errBefore
}
func (r *stubRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *stubRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *stubRows) Next() bool {
	if r.closed {
		return false
	}
	if r.idx < len(r.values) {
		r.idx++
		return true
	}
	return false
}
func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.values[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *bool:
			*d = row[i].(bool)
		case *int64:
			*d = row[i].(int64)
		case *string:
			*d = row[i].(string)
		}
	}
	return nil
}
func (r *stubRows) Values() ([]any, error) { return nil, nil }
func (r *stubRows) RawValues() [][]byte    { return nil }
func (r *stubRows) Conn() *pgx.Conn        { return nil }

type stubDB struct {
	calls int
	fn    func(call int, sql string) (pgx.Rows, error)
}

func (s *stubDB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	s.calls++
	return s.fn(s.calls, sql)
}

func TestWave54_CF0223_StatusIterationErrors(t *testing.T) {
	t.Run("query1_to_regclass_trailing_rows_err_no_row", func(t *testing.T) {
		sentinel := errors.New("synthetic query1 trailing iteration error")
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			return &stubRows{errBefore: sentinel}, nil
		}}
		entries, err := Status(t.Context(), db)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Status() = (%v, %v), want error wrapping %v", entries, err, sentinel)
		}
		if entries != nil {
			t.Fatalf("Status() entries = %#v on error, want nil", entries)
		}
	})

	t.Run("query1_to_regclass_trailing_rows_err_after_scan", func(t *testing.T) {
		sentinel := errors.New("synthetic query1 post-close error")
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			return &stubRows{
				values:     [][]any{{false}},
				errOnClose: sentinel,
			}, nil
		}}
		entries, err := Status(t.Context(), db)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Status() = (%v, %v), want error wrapping %v", entries, err, sentinel)
		}
		if entries != nil {
			t.Fatalf("Status() entries = %#v on error, want nil", entries)
		}
	})

	t.Run("check_propagates_query1_iteration_err_not_migration_required", func(t *testing.T) {
		sentinel := errors.New("synthetic check query1 iteration error")
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			return &stubRows{errBefore: sentinel}, nil
		}}
		err := Check(t.Context(), db)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Check() = %v, want error wrapping %v", err, sentinel)
		}
	})

	t.Run("query2_ledger_trailing_rows_err_after_close_returns_nil_slice", func(t *testing.T) {
		sentinel := errors.New("synthetic query2 post-close trailing error")
		exp := Expected()
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			if call == 1 {
				return &stubRows{values: [][]any{{true}}}, nil
			}
			return &stubRows{
				values:     [][]any{{exp.Version, exp.Name, exp.Checksum}},
				errOnClose: sentinel,
			}, nil
		}}
		entries, err := Status(t.Context(), db)
		if !errors.Is(err, sentinel) {
			t.Fatalf("Status() = (%v, %v), want error wrapping %v", entries, err, sentinel)
		}
		if entries != nil {
			t.Fatalf("Status() entries = %#v on query2 error, want nil", entries)
		}
	})

	t.Run("control_query1_direct_query_err", func(t *testing.T) {
		sentinel := errors.New("synthetic direct query failure")
		db := &stubDB{fn: func(int, string) (pgx.Rows, error) {
			return nil, sentinel
		}}
		entries, err := Status(t.Context(), db)
		if !errors.Is(err, sentinel) || entries != nil {
			t.Fatalf("Status() = (%#v, %v), want (nil, %v)", entries, err, sentinel)
		}
	})

	t.Run("control_absent_table_empty_result_contract", func(t *testing.T) {
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			if call != 1 {
				t.Fatalf("unexpected second query when table absent")
			}
			return &stubRows{values: [][]any{{false}}}, nil
		}}
		entries, err := Status(t.Context(), db)
		if err != nil || entries == nil || len(entries) != 0 {
			t.Fatalf("Status() = (%#v, %v), want ([]Entry{}, nil)", entries, err)
		}
	})

	t.Run("control_empty_table_empty_result_contract", func(t *testing.T) {
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			if call == 1 {
				return &stubRows{values: [][]any{{true}}}, nil
			}
			return &stubRows{values: nil}, nil
		}}
		entries, err := Status(t.Context(), db)
		if err != nil || entries == nil || len(entries) != 0 {
			t.Fatalf("Status() = (%#v, %v), want ([]Entry{}, nil)", entries, err)
		}
	})

	t.Run("control_normal_status_table_entry", func(t *testing.T) {
		exp := Expected()
		db := &stubDB{fn: func(call int, _ string) (pgx.Rows, error) {
			if call == 1 {
				return &stubRows{values: [][]any{{true}}}, nil
			}
			return &stubRows{values: [][]any{{exp.Version, exp.Name, exp.Checksum}}}, nil
		}}
		entries, err := Status(t.Context(), db)
		if err != nil || len(entries) != 1 || entries[0] != exp {
			t.Fatalf("Status() = (%#v, %v), want ([%#v], nil)", entries, err, exp)
		}
	})
}

func TestWave54_CF0223_RealPGStatusAndControls(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("WAVE54_PG_APP_DSN"))
	if dsn == "" {
		t.Skip("WAVE54_PG_APP_DSN not set; real PostgreSQL 16.16 verification runs under authorized isolated instance")
	}

	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse WAVE54_PG_APP_DSN: %v", err)
	}
	if cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port == 5432 || cfg.ConnConfig.Port == 15432 {
		t.Fatalf("refusing non-isolated target host=%q port=%d", cfg.ConnConfig.Host, cfg.ConnConfig.Port)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	defer pool.Close()

	// Verify target identity on live PostgreSQL 16.16 instance.
	var srvVer, curUser, curDB string
	var srvPort int
	var isSuper bool
	if err := pool.QueryRow(ctx, `SELECT current_setting('server_version'), current_user, current_database(), inet_server_port(), (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)`).Scan(&srvVer, &curUser, &curDB, &srvPort, &isSuper); err != nil {
		t.Fatalf("verify server identity: %v", err)
	}
	if !strings.HasPrefix(srvVer, "16.16") || isSuper || srvPort == 5432 || srvPort == 15432 {
		t.Fatalf("unexpected PG identity: version=%q user=%q db=%q port=%d super=%v", srvVer, curUser, curDB, srvPort, isSuper)
	}
	t.Logf("PG_IDENTITY|version=%s|user=%s|db=%s|port=%d|superuser=%v", srvVer, curUser, curDB, srvPort, isSuper)

	t.Run("real_pg_fresh_absent_table_returns_empty", func(t *testing.T) {
		entries, err := Status(ctx, pool)
		if err != nil || entries == nil || len(entries) != 0 {
			t.Fatalf("fresh Status() = (%#v, %v), want ([]Entry{}, nil)", entries, err)
		}
	})

	t.Run("real_pg_empty_ledger_table_returns_empty", func(t *testing.T) {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE schema_migrations(version bigint PRIMARY KEY, name text NOT NULL, checksum char(64) NOT NULL)`); err != nil {
			t.Fatalf("create temp schema_migrations: %v", err)
		}
		entries, err := Status(ctx, tx)
		if err != nil || entries == nil || len(entries) != 0 {
			t.Fatalf("empty table Status() = (%#v, %v), want ([]Entry{}, nil)", entries, err)
		}
	})

	t.Run("real_pg_simple_protocol_aborted_tx_error_not_swallowed", func(t *testing.T) {
		simpleCfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("parse dsn: %v", err)
		}
		simpleCfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		conn, err := pgx.ConnectConfig(ctx, simpleCfg)
		if err != nil {
			t.Fatalf("connect simple protocol: %v", err)
		}
		defer conn.Close(ctx)

		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, `SELECT 1 / 0`); err == nil {
			t.Fatalf("expected division by zero to abort tx")
		}
		entries, err := Status(ctx, tx)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "25P02" {
			t.Fatalf("Status(aborted tx) = (%#v, %v), want PostgreSQL 25P02 error (not silent empty slice)", entries, err)
		}
		if entries != nil {
			t.Fatalf("Status(aborted tx) returned non-nil entries=%#v alongside error", entries)
		}
	})

	t.Run("real_pg_up_status_check_and_readback", func(t *testing.T) {
		if err := Up(ctx, pool); err != nil {
			t.Fatalf("Up() failed: %v", err)
		}
		entries, err := Status(ctx, pool)
		exp := Expected()
		if err != nil || len(entries) != 1 || entries[0] != exp {
			t.Fatalf("Status() after Up = (%#v, %v), want ([%#v], nil)", entries, err, exp)
		}
		if err := Check(ctx, pool); err != nil {
			t.Fatalf("Check() after Up failed: %v", err)
		}
		// Idempotent second Up must succeed cleanly without altering ledger.
		if err := Up(ctx, pool); err != nil {
			t.Fatalf("second Up() failed: %v", err)
		}
		var cnt int
		var dbChecksum string
		if err := pool.QueryRow(ctx, `SELECT count(*), min(checksum) FROM schema_migrations WHERE version = 1 AND name = 'baseline_v1_5'`).Scan(&cnt, &dbChecksum); err != nil {
			t.Fatalf("readback schema_migrations: %v", err)
		}
		if cnt != 1 || dbChecksum != exp.Checksum {
			t.Fatalf("readback mismatch: cnt=%d checksum=%q want=%q", cnt, dbChecksum, exp.Checksum)
		}
		t.Logf("PG_READBACK|schema_migrations_count=%d|version=1|checksum=%s", cnt, dbChecksum)
	})
}
