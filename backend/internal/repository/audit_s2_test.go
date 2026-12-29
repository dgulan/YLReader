package repository

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/pkg/crypto"
)

func TestAuditS2SealHeaderRejectsReservedEnvelopeKeyWithoutKeyring(t *testing.T) {
	prev := crypto.DefaultKeyring()
	crypto.SetDefaultKeyring(nil)
	defer crypto.SetDefaultKeyring(prev)

	src := &BookSource{
		ID:     uuid.New(),
		UserID: uuid.New(),
		Header: json.RawMessage(`{"__enc":"v1:fake:payload","User-Agent":"x"}`),
	}
	if _, err := sealSourceHeaderValue(src); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for reserved __enc without keyring, got %v", err)
	}

	okSrc := &BookSource{
		ID:     uuid.New(),
		UserID: uuid.New(),
		Header: json.RawMessage(`{"User-Agent":"ylreader"}`),
	}
	got, err := sealSourceHeaderValue(okSrc)
	if err != nil || string(got) != `{"User-Agent":"ylreader"}` {
		t.Fatalf("normal plaintext header failed: got=%s err=%v", string(got), err)
	}
}

type auditS2JobClaimSpy struct {
	Querier
	lastSQL string
}

func (s *auditS2JobClaimSpy) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	s.lastSQL = sql
	return scanImportRow(func(...any) error { return pgx.ErrNoRows })
}

func TestAuditS2ClaimByIDChecksRetryExpiry(t *testing.T) {
	spy := &auditS2JobClaimSpy{}
	repo := NewJobRepository()
	_, err := repo.ClaimByID(context.Background(), spy, uuid.New(), "worker-1", time.Minute)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if !strings.Contains(spy.lastSQL, "(expires_at IS NULL OR expires_at <= now())") {
		t.Fatalf("ClaimByID SQL missing retry expiry predicate: %s", spy.lastSQL)
	}
}

type auditS2PreviewTx struct {
	pgx.Tx
	locked    bool
	lockArg   int64
	savepoint int
}

func (tx *auditS2PreviewTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "pg_advisory_xact_lock") {
		tx.locked = true
		if len(args) == 1 {
			tx.lockArg, _ = args[0].(int64)
		}
		return pgconn.NewCommandTag("SELECT 1"), nil
	}
	return pgconn.NewCommandTag("OK"), nil
}

func (tx *auditS2PreviewTx) Begin(_ context.Context) (pgx.Tx, error) {
	tx.savepoint++
	return tx, nil
}

func (tx *auditS2PreviewTx) Commit(_ context.Context) error   { return nil }
func (tx *auditS2PreviewTx) Rollback(_ context.Context) error { return nil }

func TestAuditS2ImportPreviewAcquiresUserAdvisoryLock(t *testing.T) {
	tx := &auditS2PreviewTx{}
	userID := uuid.New()
	rep, err := NewImportExportRepository().Import(context.Background(), tx, userID, nil, ImportOptions{
		DryRun:    true,
		Overwrite: "update",
	})
	if err != nil {
		t.Fatalf("preview import: %v", err)
	}
	if rep.Total != 0 {
		t.Fatalf("unexpected total: %d", rep.Total)
	}
	if !tx.locked || tx.lockArg != sourceImportPreviewLockKey(userID) {
		t.Fatalf("expected per-user advisory xact lock, locked=%v key=%d want=%d", tx.locked, tx.lockArg, sourceImportPreviewLockKey(userID))
	}
}
