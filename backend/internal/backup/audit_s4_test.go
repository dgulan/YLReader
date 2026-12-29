package backup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type auditS4Row struct{ fn func(...any) error }

func (r auditS4Row) Scan(dest ...any) error { return r.fn(dest...) }

type auditS4Tx struct {
	pgx.Tx
	row pgx.Row
}

func (tx *auditS4Tx) QueryRow(context.Context, string, ...any) pgx.Row { return tx.row }

func TestAuditS4ValidateNoPendingStorageCleanupsPropagatesQueryErrors(t *testing.T) {
	dbErr := errors.New("connection reset by peer")
	tx := &auditS4Tx{row: auditS4Row{fn: func(...any) error { return dbErr }}}
	err := validateNoPendingStorageCleanups(context.Background(), tx)
	if !errors.Is(err, dbErr) || errors.Is(err, ErrPendingStorageCleanup) {
		t.Fatalf("expected raw DB error, got %v", err)
	}

	txPending := &auditS4Tx{row: auditS4Row{fn: func(dest ...any) error {
		*dest[0].(*int64) = 2
		return nil
	}}}
	if err := validateNoPendingStorageCleanups(context.Background(), txPending); !errors.Is(err, ErrPendingStorageCleanup) {
		t.Fatalf("expected ErrPendingStorageCleanup when pending > 0, got %v", err)
	}

	txClear := &auditS4Tx{row: auditS4Row{fn: func(dest ...any) error {
		*dest[0].(*int64) = 0
		return nil
	}}}
	if err := validateNoPendingStorageCleanups(context.Background(), txClear); err != nil {
		t.Fatalf("expected nil when pending == 0, got %v", err)
	}
}

func TestAuditS4RestoreLockSQLCoversIdentityAndAllTargetTables(t *testing.T) {
	sql := v2RestoreLockSQL()
	for _, want := range []string{
		"LOCK TABLE ",
		"public.product_database_identity",
		"public.users",
		"public.books",
		"public.chapters",
		"public.browser_sessions",
		"public.jobs",
		"IN EXCLUSIVE MODE NOWAIT",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("v2RestoreLockSQL missing %q: %s", want, sql)
		}
	}
}
