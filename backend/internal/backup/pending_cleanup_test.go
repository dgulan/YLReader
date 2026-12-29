package backup

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

type stubCountRow struct {
	count int64
	err   error
}

func (r stubCountRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*int64)) = r.count
	return nil
}

type stubCleanupCheckTx struct {
	pgx.Tx
	row stubCountRow
}

func (t stubCleanupCheckTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return t.row
}

func TestPendingStorageCleanupBlocksBackupWithClearError(t *testing.T) {
	if err := appStageErr(ErrPendingStorageCleanup); !errors.Is(err, ErrPendingStorageCleanup) {
		t.Fatalf("appStageErr(ErrPendingStorageCleanup) = %v", err)
	}
	if err := validateNoPendingStorageCleanups(t.Context(), stubCleanupCheckTx{row: stubCountRow{count: 0}}); err != nil {
		t.Fatalf("expected nil when no pending cleanup exists, got %v", err)
	}
	if err := validateNoPendingStorageCleanups(t.Context(), stubCleanupCheckTx{row: stubCountRow{count: 2}}); !errors.Is(err, ErrPendingStorageCleanup) {
		t.Fatalf("expected ErrPendingStorageCleanup when pending > 0, got %v", err)
	}
	queryErr := errors.New("query failed")
	if err := validateNoPendingStorageCleanups(t.Context(), stubCleanupCheckTx{row: stubCountRow{err: queryErr}}); !errors.Is(err, queryErr) || errors.Is(err, ErrPendingStorageCleanup) {
		t.Fatalf("expected raw query error on query failure, got %v", err)
	}
}
