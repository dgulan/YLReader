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

const w60ExpectedBaselineChecksum = "7e275f0f5dc37fa7b0834bd3d80da7c192f7bc7b854041f2f1e99b0cae3c3e51"

type w60CF0221Rows struct {
	values     [][]any
	idx        int
	closed     bool
	errBefore  error
	errOnClose error
	errActive  error
}

func (r *w60CF0221Rows) Close() {
	r.closed = true
	if r.errOnClose != nil {
		r.errActive = r.errOnClose
	}
}

func (r *w60CF0221Rows) Err() error {
	if r.errActive != nil {
		return r.errActive
	}
	return r.errBefore
}

func (r *w60CF0221Rows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *w60CF0221Rows) FieldDescriptions() []pgconn.FieldDescription { return nil }

func (r *w60CF0221Rows) Next() bool {
	if r.closed {
		return false
	}
	if r.idx < len(r.values) {
		r.idx++
		return true
	}
	return false
}

func (r *w60CF0221Rows) Scan(dest ...any) error {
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

func (r *w60CF0221Rows) Values() ([]any, error) { return nil, nil }
func (r *w60CF0221Rows) RawValues() [][]byte    { return nil }
func (r *w60CF0221Rows) Conn() *pgx.Conn        { return nil }

type w60CF0221DB struct {
	calls int
	fn    func(call int, sql string) (pgx.Rows, error)
}

func (s *w60CF0221DB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	s.calls++
	return s.fn(s.calls, sql)
}

type w60CF0221Tx struct {
	queryCalls      int
	queryFn         func(call int, sql string) (pgx.Rows, error)
	execSQLs        []string
	advisoryLocked  bool
	ddlExecuted     bool
	insertExecuted  bool
	committed       bool
	rolledBack      bool
	closed          bool
	execErrOverride error
}

func (tx *w60CF0221Tx) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("nested begin unsupported in stub")
}

func (tx *w60CF0221Tx) Commit(context.Context) error {
	if tx.closed {
		return pgx.ErrTxClosed
	}
	tx.committed = true
	tx.closed = true
	return nil
}

func (tx *w60CF0221Tx) Rollback(context.Context) error {
	if tx.closed {
		return pgx.ErrTxClosed
	}
	tx.rolledBack = true
	tx.closed = true
	return nil
}

func (tx *w60CF0221Tx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unsupported")
}

func (tx *w60CF0221Tx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (tx *w60CF0221Tx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (tx *w60CF0221Tx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unsupported")
}

func (tx *w60CF0221Tx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	tx.execSQLs = append(tx.execSQLs, sql)
	if tx.execErrOverride != nil {
		return pgconn.CommandTag{}, tx.execErrOverride
	}
	switch {
	case strings.Contains(sql, "pg_advisory_xact_lock"):
		tx.advisoryLocked = true
	case strings.Contains(sql, "INSERT INTO schema_migrations"):
		tx.insertExecuted = true
	default:
		tx.ddlExecuted = true
	}
	return pgconn.CommandTag{}, nil
}

func (tx *w60CF0221Tx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	tx.queryCalls++
	return tx.queryFn(tx.queryCalls, sql)
}

func (tx *w60CF0221Tx) QueryRow(context.Context, string, ...any) pgx.Row { return nil }
func (tx *w60CF0221Tx) Conn() *pgx.Conn                                  { return nil }

type w60CF0221Beginner struct {
	tx  *w60CF0221Tx
	err error
}

func (b *w60CF0221Beginner) Begin(context.Context) (pgx.Tx, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.tx, nil
}

func w60LedgerQueryFn(tableExists bool, entries []Entry) func(call int, sql string) (pgx.Rows, error) {
	return func(call int, _ string) (pgx.Rows, error) {
		if call == 1 {
			return &w60CF0221Rows{values: [][]any{{tableExists}}}, nil
		}
		vals := make([][]any, 0, len(entries))
		for _, e := range entries {
			vals = append(vals, []any{e.Version, e.Name, e.Checksum})
		}
		return &w60CF0221Rows{values: vals}, nil
	}
}

func TestWave60_CF0221_LedgerConsistencyAndControls(t *testing.T) {
	exp := Expected()

	t.Run("red_validate_rejects_duplicate_expected_entries", func(t *testing.T) {
		for _, n := range []int{2, 3} {
			dup := make([]Entry, n)
			for i := range dup {
				dup[i] = exp
			}
			err := validate(dup)
			if err == nil {
				t.Fatalf("validate(%d duplicate Expected() entries) = nil, want duplicate ledger error", n)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
				t.Fatalf("validate(%d duplicate Expected() entries) err = %q, want error mentioning duplicate", n, err.Error())
			}
		}
	})

	t.Run("red_check_rejects_duplicate_expected_entries_as_duplicate", func(t *testing.T) {
		db := &w60CF0221DB{fn: w60LedgerQueryFn(true, []Entry{exp, exp})}
		err := Check(t.Context(), db)
		if err == nil {
			t.Fatalf("Check(duplicate ledger) = nil, want duplicate ledger error")
		}
		low := strings.ToLower(err.Error())
		if !strings.Contains(low, "duplicate") || strings.Contains(low, "migration required") {
			t.Fatalf("Check(duplicate ledger) err = %q, want duplicate ledger error (not 'migration required')", err.Error())
		}
	})

	t.Run("red_up_rejects_duplicate_expected_entries_rolls_back_without_commit_or_ddl", func(t *testing.T) {
		tx := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, []Entry{exp, exp})}
		beg := &w60CF0221Beginner{tx: tx}
		err := Up(t.Context(), beg)
		if err == nil {
			t.Fatalf("Up(duplicate ledger) = nil, want duplicate ledger error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			t.Fatalf("Up(duplicate ledger) err = %q, want duplicate ledger error", err.Error())
		}
		if tx.committed || !tx.rolledBack {
			t.Fatalf("Up(duplicate ledger) tx state committed=%v rolledBack=%v, want committed=false rolledBack=true", tx.committed, tx.rolledBack)
		}
		if tx.ddlExecuted || tx.insertExecuted {
			t.Fatalf("Up(duplicate ledger) executed DDL=%v insert=%v, want both false", tx.ddlExecuted, tx.insertExecuted)
		}
	})

	t.Run("red_up_in_transaction_rejects_duplicate_expected_entries_preserves_caller_tx", func(t *testing.T) {
		tx := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, []Entry{exp, exp})}
		err := UpInTransaction(t.Context(), tx)
		if err == nil {
			t.Fatalf("UpInTransaction(duplicate ledger) = nil, want duplicate ledger error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			t.Fatalf("UpInTransaction(duplicate ledger) err = %q, want duplicate ledger error", err.Error())
		}
		if tx.committed || tx.rolledBack {
			t.Fatalf("UpInTransaction(duplicate ledger) mutated caller tx ownership: committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
		}
		if tx.ddlExecuted || tx.insertExecuted {
			t.Fatalf("UpInTransaction(duplicate ledger) executed DDL=%v insert=%v, want both false", tx.ddlExecuted, tx.insertExecuted)
		}
	})

	t.Run("control_expected_baseline_checksum_immutable", func(t *testing.T) {
		if exp.Version != 1 || exp.Name != "baseline_v1_5" || exp.Checksum != w60ExpectedBaselineChecksum {
			t.Fatalf("Expected() drifted: got %+v, want version=1 name=baseline_v1_5 checksum=%s", exp, w60ExpectedBaselineChecksum)
		}
	})

	t.Run("control_empty_ledger_validate_check_up_and_up_in_tx", func(t *testing.T) {
		if err := validate([]Entry{}); err != nil {
			t.Fatalf("validate(empty) = %v, want nil", err)
		}
		db := &w60CF0221DB{fn: w60LedgerQueryFn(false, nil)}
		if err := Check(t.Context(), db); err == nil || !strings.Contains(err.Error(), "migration required") {
			t.Fatalf("Check(empty) = %v, want migration required error", err)
		}

		txUp := &w60CF0221Tx{queryFn: w60LedgerQueryFn(false, nil)}
		if err := Up(t.Context(), &w60CF0221Beginner{tx: txUp}); err != nil {
			t.Fatalf("Up(empty) = %v, want nil", err)
		}
		if !txUp.advisoryLocked || !txUp.ddlExecuted || !txUp.insertExecuted || !txUp.committed || txUp.rolledBack {
			t.Fatalf("Up(empty) unexpected tx state: lock=%v ddl=%v ins=%v commit=%v rb=%v",
				txUp.advisoryLocked, txUp.ddlExecuted, txUp.insertExecuted, txUp.committed, txUp.rolledBack)
		}

		txCaller := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, nil)}
		if err := UpInTransaction(t.Context(), txCaller); err != nil {
			t.Fatalf("UpInTransaction(empty) = %v, want nil", err)
		}
		if !txCaller.advisoryLocked || !txCaller.ddlExecuted || !txCaller.insertExecuted || txCaller.committed || txCaller.rolledBack {
			t.Fatalf("UpInTransaction(empty) unexpected tx state: lock=%v ddl=%v ins=%v commit=%v rb=%v",
				txCaller.advisoryLocked, txCaller.ddlExecuted, txCaller.insertExecuted, txCaller.committed, txCaller.rolledBack)
		}
	})

	t.Run("control_valid_single_entry_idempotent", func(t *testing.T) {
		if err := validate([]Entry{exp}); err != nil {
			t.Fatalf("validate(valid) = %v, want nil", err)
		}
		db := &w60CF0221DB{fn: w60LedgerQueryFn(true, []Entry{exp})}
		if err := Check(t.Context(), db); err != nil {
			t.Fatalf("Check(valid) = %v, want nil", err)
		}

		txUp := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, []Entry{exp})}
		if err := Up(t.Context(), &w60CF0221Beginner{tx: txUp}); err != nil {
			t.Fatalf("Up(valid) = %v, want nil", err)
		}
		if !txUp.advisoryLocked || txUp.ddlExecuted || txUp.insertExecuted || !txUp.committed || txUp.rolledBack {
			t.Fatalf("Up(valid) unexpected tx state: lock=%v ddl=%v ins=%v commit=%v rb=%v",
				txUp.advisoryLocked, txUp.ddlExecuted, txUp.insertExecuted, txUp.committed, txUp.rolledBack)
		}

		txCaller := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, []Entry{exp})}
		if err := UpInTransaction(t.Context(), txCaller); err != nil {
			t.Fatalf("UpInTransaction(valid) = %v, want nil", err)
		}
		if !txCaller.advisoryLocked || txCaller.ddlExecuted || txCaller.insertExecuted || txCaller.committed || txCaller.rolledBack {
			t.Fatalf("UpInTransaction(valid) unexpected tx state: lock=%v ddl=%v ins=%v commit=%v rb=%v",
				txCaller.advisoryLocked, txCaller.ddlExecuted, txCaller.insertExecuted, txCaller.committed, txCaller.rolledBack)
		}
	})

	t.Run("control_wrong_version_checksum_name_and_mixed_entries_rejected", func(t *testing.T) {
		badVer := exp
		badVer.Version = 2
		badSum := exp
		badSum.Checksum = strings.Repeat("0", 64)
		badName := exp
		badName.Name = "baseline_v1_4"

		cases := []struct {
			label   string
			entries []Entry
		}{
			{"wrong_version", []Entry{badVer}},
			{"wrong_checksum", []Entry{badSum}},
			{"wrong_name", []Entry{badName}},
			{"mixed_expected_and_future_version", []Entry{exp, badVer}},
			{"mixed_expected_and_bad_checksum", []Entry{exp, badSum}},
		}
		for _, tc := range cases {
			if err := validate(tc.entries); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
				t.Fatalf("%s: validate() = %v, want unknown migration or checksum mismatch", tc.label, err)
			}
			db := &w60CF0221DB{fn: w60LedgerQueryFn(true, tc.entries)}
			if err := Check(t.Context(), db); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
				t.Fatalf("%s: Check() = %v, want unknown migration or checksum mismatch", tc.label, err)
			}
			txUp := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, tc.entries)}
			if err := Up(t.Context(), &w60CF0221Beginner{tx: txUp}); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
				t.Fatalf("%s: Up() = %v, want unknown migration or checksum mismatch", tc.label, err)
			}
			if txUp.committed || !txUp.rolledBack || txUp.ddlExecuted || txUp.insertExecuted {
				t.Fatalf("%s: Up() tx state commit=%v rb=%v ddl=%v ins=%v", tc.label, txUp.committed, txUp.rolledBack, txUp.ddlExecuted, txUp.insertExecuted)
			}
			txCaller := &w60CF0221Tx{queryFn: w60LedgerQueryFn(true, tc.entries)}
			if err := UpInTransaction(t.Context(), txCaller); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
				t.Fatalf("%s: UpInTransaction() = %v, want unknown migration or checksum mismatch", tc.label, err)
			}
			if txCaller.committed || txCaller.rolledBack || txCaller.ddlExecuted || txCaller.insertExecuted {
				t.Fatalf("%s: UpInTransaction() tx state commit=%v rb=%v ddl=%v ins=%v", tc.label, txCaller.committed, txCaller.rolledBack, txCaller.ddlExecuted, txCaller.insertExecuted)
			}
		}
	})

	t.Run("control_wave54_rows_err_propagation_preserved", func(t *testing.T) {
		sentinelQ1 := errors.New("wave60 synthetic q1 trailing rows err")
		q1Fn := func(call int, _ string) (pgx.Rows, error) {
			return &w60CF0221Rows{values: [][]any{{false}}, errOnClose: sentinelQ1}, nil
		}
		if entries, err := Status(t.Context(), &w60CF0221DB{fn: q1Fn}); !errors.Is(err, sentinelQ1) || entries != nil {
			t.Fatalf("Status(q1 err) = (%#v, %v), want (nil, %v)", entries, err, sentinelQ1)
		}
		if err := Check(t.Context(), &w60CF0221DB{fn: q1Fn}); !errors.Is(err, sentinelQ1) {
			t.Fatalf("Check(q1 err) = %v, want %v", err, sentinelQ1)
		}
		txUp := &w60CF0221Tx{queryFn: q1Fn}
		if err := Up(t.Context(), &w60CF0221Beginner{tx: txUp}); !errors.Is(err, sentinelQ1) || txUp.committed || !txUp.rolledBack {
			t.Fatalf("Up(q1 err) = %v commit=%v rb=%v", err, txUp.committed, txUp.rolledBack)
		}

		sentinelQ2 := errors.New("wave60 synthetic q2 trailing rows err")
		q2Fn := func(call int, _ string) (pgx.Rows, error) {
			if call == 1 {
				return &w60CF0221Rows{values: [][]any{{true}}}, nil
			}
			return &w60CF0221Rows{values: [][]any{{exp.Version, exp.Name, exp.Checksum}}, errOnClose: sentinelQ2}, nil
		}
		txCaller := &w60CF0221Tx{queryFn: q2Fn}
		if err := UpInTransaction(t.Context(), txCaller); !errors.Is(err, sentinelQ2) || txCaller.committed || txCaller.rolledBack {
			t.Fatalf("UpInTransaction(q2 err) = %v commit=%v rb=%v", err, txCaller.committed, txCaller.rolledBack)
		}
	})
}

func w60RequireOrSkipRealPG(t *testing.T, envKey string) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(envKey))
	if dsn != "" {
		return dsn
	}
	if strings.TrimSpace(os.Getenv("YLREADER_REQUIRE_REAL_PG")) == "1" {
		t.Fatalf("%s is required when YLREADER_REQUIRE_REAL_PG=1 (skipping is forbidden)", envKey)
	}
	t.Skipf("%s not set; real PostgreSQL 16.16 verification runs under authorized isolated instance", envKey)
	return ""
}

func w60ConnectIsolatedPG(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	if cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port == 5432 || cfg.ConnConfig.Port == 15432 {
		t.Fatalf("refusing non-isolated target host=%q port=%d", cfg.ConnConfig.Host, cfg.ConnConfig.Port)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect isolated pool: %v", err)
	}
	t.Cleanup(pool.Close)

	var srvVer, curUser, curDB, curSchema string
	var srvPort int
	var isSuper bool
	if err := pool.QueryRow(ctx, `SELECT current_setting('server_version'), current_user, current_database(), current_schema(), inet_server_port(), (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)`).Scan(
		&srvVer, &curUser, &curDB, &curSchema, &srvPort, &isSuper,
	); err != nil {
		t.Fatalf("verify PG identity: %v", err)
	}
	if !strings.HasPrefix(srvVer, "16.16") || isSuper || srvPort == 5432 || srvPort == 15432 {
		t.Fatalf("unexpected PG identity: version=%q user=%q db=%q schema=%q port=%d super=%v", srvVer, curUser, curDB, curSchema, srvPort, isSuper)
	}
	t.Logf("PG_IDENTITY|version=%s|user=%s|db=%s|schema=%s|port=%d|superuser=%v", srvVer, curUser, curDB, curSchema, srvPort, isSuper)
	return pool
}

func TestWave60_CF0221_RealPGLedgerAndMigrationControls(t *testing.T) {
	normalDSN := w60RequireOrSkipRealPG(t, "WAVE60_PG_CF0221_NORMAL_DSN")
	dupDSN := w60RequireOrSkipRealPG(t, "WAVE60_PG_CF0221_DUP_DSN")

	exp := Expected()

	t.Run("red_real_pg_duplicate_ledger_rows_rejected_by_up_upintx_and_check", func(t *testing.T) {
		ctx := t.Context()
		pool := w60ConnectIsolatedPG(t, dupDSN)

		// Seed a drifted schema_migrations table lacking PRIMARY KEY with two identical Expected() rows.
		if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version bigint NOT NULL, name text NOT NULL, checksum char(64) NOT NULL, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
			t.Fatalf("create drifted schema_migrations: %v", err)
		}
		if _, err := pool.Exec(ctx, `TRUNCATE schema_migrations`); err != nil {
			t.Fatalf("truncate drifted schema_migrations: %v", err)
		}
		for i := 0; i < 2; i++ {
			if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations(version,name,checksum) VALUES($1,$2,$3)`, exp.Version, exp.Name, exp.Checksum); err != nil {
				t.Fatalf("insert duplicate ledger row %d: %v", i, err)
			}
		}

		entries, err := Status(ctx, pool)
		if err != nil || len(entries) != 2 || entries[0] != exp || entries[1] != exp {
			t.Fatalf("Status(drifted dup table) = (%#v, %v), want 2 identical Expected() entries", entries, err)
		}

		upErr := Up(ctx, pool)
		if upErr == nil || !strings.Contains(strings.ToLower(upErr.Error()), "duplicate") {
			t.Fatalf("real PG Up(duplicate ledger) = %v, want duplicate ledger error", upErr)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx for UpInTransaction: %v", err)
		}
		upTxErr := UpInTransaction(ctx, tx)
		if upTxErr == nil || !strings.Contains(strings.ToLower(upTxErr.Error()), "duplicate") {
			_ = tx.Rollback(ctx)
			t.Fatalf("real PG UpInTransaction(duplicate ledger) = %v, want duplicate ledger error", upTxErr)
		}
		// Caller must still own the transaction.
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			t.Fatalf("caller tx.Rollback after UpInTransaction error failed: %v", rbErr)
		}

		chkErr := Check(ctx, pool)
		if chkErr == nil || !strings.Contains(strings.ToLower(chkErr.Error()), "duplicate") || strings.Contains(strings.ToLower(chkErr.Error()), "migration required") {
			t.Fatalf("real PG Check(duplicate ledger) = %v, want duplicate ledger error (not 'migration required')", chkErr)
		}

		var cnt int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&cnt); err != nil || cnt != 2 {
			t.Fatalf("duplicate ledger row count after rejected calls = (%d, %v), want (2, nil)", cnt, err)
		}
		t.Logf("PG_DUP_LEDGER_VERIFIED|rows=%d|up_err=%q|up_in_tx_err=%q|check_err=%q", cnt, upErr.Error(), upTxErr.Error(), chkErr.Error())
	})

	t.Run("control_real_pg_fresh_install_up_in_tx_ownership_and_idempotent_up", func(t *testing.T) {
		ctx := t.Context()
		pool := w60ConnectIsolatedPG(t, normalDSN)

		entries, err := Status(ctx, pool)
		if err != nil || len(entries) != 0 {
			t.Fatalf("fresh Status() = (%#v, %v), want empty", entries, err)
		}
		if err := Check(ctx, pool); err == nil || !strings.Contains(err.Error(), "migration required") {
			t.Fatalf("fresh Check() = %v, want migration required", err)
		}

		// Verify UpInTransaction does not commit caller tx: install inside tx, verify inside tx, then roll back.
		tx1, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx1: %v", err)
		}
		if err := UpInTransaction(ctx, tx1); err != nil {
			_ = tx1.Rollback(ctx)
			t.Fatalf("UpInTransaction(fresh tx1) = %v, want nil", err)
		}
		if err := Check(ctx, tx1); err != nil {
			_ = tx1.Rollback(ctx)
			t.Fatalf("Check(inside tx1) = %v, want nil", err)
		}
		if err := tx1.Rollback(ctx); err != nil {
			t.Fatalf("tx1.Rollback() = %v, want nil (caller owns tx)", err)
		}
		entriesAfterRB, err := Status(ctx, pool)
		if err != nil || len(entriesAfterRB) != 0 {
			t.Fatalf("Status after rolled-back UpInTransaction = (%#v, %v), want empty", entriesAfterRB, err)
		}

		// Normal Up installs baseline and commits.
		if err := Up(ctx, pool); err != nil {
			t.Fatalf("Up(fresh) = %v, want nil", err)
		}
		entries, err = Status(ctx, pool)
		if err != nil || len(entries) != 1 || entries[0] != exp {
			t.Fatalf("Status after Up = (%#v, %v), want [%+v]", entries, err, exp)
		}
		if err := Check(ctx, pool); err != nil {
			t.Fatalf("Check after Up = %v, want nil", err)
		}
		// Idempotent second Up.
		if err := Up(ctx, pool); err != nil {
			t.Fatalf("second Up() = %v, want nil", err)
		}
		// Idempotent UpInTransaction preserving caller tx commit ownership.
		tx2, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx2: %v", err)
		}
		if err := UpInTransaction(ctx, tx2); err != nil {
			_ = tx2.Rollback(ctx)
			t.Fatalf("idempotent UpInTransaction(tx2) = %v, want nil", err)
		}
		if err := tx2.Commit(ctx); err != nil {
			t.Fatalf("tx2.Commit() = %v, want nil (caller owns tx)", err)
		}

		var cnt, tblCount int
		var dbChecksum string
		if err := pool.QueryRow(ctx, `SELECT count(*), min(checksum) FROM schema_migrations WHERE version = 1 AND name = 'baseline_v1_5'`).Scan(&cnt, &dbChecksum); err != nil {
			t.Fatalf("readback schema_migrations: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`).Scan(&tblCount); err != nil {
			t.Fatalf("count public tables: %v", err)
		}
		if cnt != 1 || dbChecksum != w60ExpectedBaselineChecksum || tblCount != 14 {
			t.Fatalf("readback mismatch: cnt=%d checksum=%q tables=%d", cnt, dbChecksum, tblCount)
		}
		t.Logf("PG_NORMAL_READBACK|schema_migrations_count=%d|checksum=%s|public_tables=%d", cnt, dbChecksum, tblCount)
	})

	t.Run("control_real_pg_wrong_checksum_and_unknown_version_rejected_in_tx", func(t *testing.T) {
		ctx := t.Context()
		pool := w60ConnectIsolatedPG(t, normalDSN)

		// Wrong checksum inside rolled-back tx.
		txBadSum, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin txBadSum: %v", err)
		}
		defer txBadSum.Rollback(ctx)
		if _, err := txBadSum.Exec(ctx, `UPDATE schema_migrations SET checksum = $1`, strings.Repeat("0", 64)); err != nil {
			t.Fatalf("alter checksum in tx: %v", err)
		}
		if err := Check(ctx, txBadSum); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
			t.Fatalf("Check(bad checksum) = %v, want mismatch error", err)
		}
		if err := UpInTransaction(ctx, txBadSum); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
			t.Fatalf("UpInTransaction(bad checksum) = %v, want mismatch error", err)
		}
		if err := txBadSum.Rollback(ctx); err != nil {
			t.Fatalf("rollback txBadSum: %v", err)
		}

		// Unknown version inside rolled-back tx.
		txBadVer, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin txBadVer: %v", err)
		}
		defer txBadVer.Rollback(ctx)
		if _, err := txBadVer.Exec(ctx, `UPDATE schema_migrations SET version = 99`); err != nil {
			t.Fatalf("alter version in tx: %v", err)
		}
		if err := Check(ctx, txBadVer); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
			t.Fatalf("Check(unknown version) = %v, want mismatch error", err)
		}
		if err := UpInTransaction(ctx, txBadVer); err == nil || !strings.Contains(err.Error(), "unknown migration or checksum mismatch") {
			t.Fatalf("UpInTransaction(unknown version) = %v, want mismatch error", err)
		}
		if err := txBadVer.Rollback(ctx); err != nil {
			t.Fatalf("rollback txBadVer: %v", err)
		}

		// Original ledger row remains intact and valid.
		if err := Check(ctx, pool); err != nil {
			t.Fatalf("Check after rolled-back negative tests = %v, want nil", err)
		}
	})
}
