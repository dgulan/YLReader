package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/semaphore"
)

const (
	DefaultBrowserPersistenceDays = 30
	browserSessionLimit           = 100
)

// BrowserSessions is the PostgreSQL-backed v2 credential store. A deployment
// must choose the v2 database and use the cookie-based HTTP adapter; this type
// neither reads nor accepts legacy bearer or refresh credentials.
type BrowserSessions struct {
	pool     *pgxpool.Pool
	remember time.Duration
	verify   *semaphore.Weighted
}

func NewBrowserSessions(pool *pgxpool.Pool, rememberDays int) (*BrowserSessions, error) {
	if pool == nil {
		return nil, errors.New("v2 browser sessions require a database pool")
	}
	if rememberDays < 1 || rememberDays > 90 {
		return nil, errors.New("v2 persistent session lifetime must be 1–90 days")
	}
	return &BrowserSessions{pool: pool, remember: time.Duration(rememberDays) * 24 * time.Hour, verify: semaphore.NewWeighted(maxConcurrentArgonVerify)}, nil
}

type BrowserPrincipal struct {
	UserID          uuid.UUID
	DeviceSessionID uuid.UUID
}

type BrowserSessionInfo struct {
	ID         uuid.UUID
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Persistent bool
}

type BrowserAccount struct {
	ID          uuid.UUID
	Username    string
	DisplayName *string
	Role        string
	CreatedAt   time.Time
	LastLoginAt *time.Time
}

func browserDigest(secret string) ([]byte, error) {
	if len(secret) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, ErrUnauthorized
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	if err != nil || len(key) != 32 {
		return nil, ErrUnauthorized
	}
	digest := sha256.Sum256(key)
	return digest[:], nil
}

// SeedAdmin creates only the first admin on a fresh v2 installation.
func (a *BrowserSessions) SeedAdmin(ctx context.Context, username, password string) (bool, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock(7931461250614)"); err != nil {
		return false, err
	}
	var exists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.users)").Scan(&exists); err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	// Existing installs keep their original seed config and passwords. Only a
	// first-user insert is subject to the current new-password policy.
	if !ValidManagedPassword(password) {
		return false, ErrAccountInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO public.users(username,password_hash,role) VALUES($1,$2,'admin')", username, hash); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// LoginAccountKey uses PostgreSQL's own case mapping, identical to Login.
func (a *BrowserSessions) LoginAccountKey(ctx context.Context, name string) (string, error) {
	var key string
	err := a.pool.QueryRow(ctx, "SELECT lower($1::text)", strings.TrimSpace(name)).Scan(&key)
	return key, err
}

func (a *BrowserSessions) Login(ctx context.Context, username, password string, persistent bool) (BrowserAccount, BrowserSessionInfo, string, error) {
	var account BrowserAccount
	var info BrowserSessionInfo
	var hash string
	var disabled bool
	username = strings.TrimSpace(username)
	err := a.pool.QueryRow(ctx, "SELECT id,password_hash,is_disabled FROM public.users WHERE lower(username)=lower($1)", username).Scan(&account.ID, &hash, &disabled)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return account, info, "", err
	}
	unknown := errors.Is(err, pgx.ErrNoRows)
	if unknown {
		hash = dummyHash
	}
	if err = a.verify.Acquire(ctx, 1); err != nil {
		return account, info, "", err
	}
	ok, checkErr := VerifyPassword(hash, password)
	a.verify.Release(1)
	if ctx.Err() != nil {
		return account, info, "", ctx.Err()
	}
	if checkErr != nil || !ok || disabled || unknown {
		return BrowserAccount{}, info, "", ErrInvalidCredentials
	}

	// Recheck the credential under the account row lock. A concurrent
	// password/disable/username update cannot create a session with stale credentials.
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return account, info, "", err
	}
	defer rollbackBrowser(ctx, tx)
	var rechecked string
	err = tx.QueryRow(ctx, "SELECT username,display_name,role,created_at,password_hash,is_disabled FROM public.users WHERE id=$1 AND lower(username)=lower($2) FOR UPDATE", account.ID, username).Scan(&account.Username, &account.DisplayName, &account.Role, &account.CreatedAt, &rechecked, &disabled)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (disabled || subtle.ConstantTimeCompare([]byte(hash), []byte(rechecked)) != 1)) {
		return BrowserAccount{}, info, "", ErrInvalidCredentials
	}
	if err != nil {
		return BrowserAccount{}, info, "", err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return account, info, "", err
	}
	digest := sha256.Sum256(key[:])
	ttl := 24 * time.Hour
	if persistent {
		ttl = a.remember
	}
	err = tx.QueryRow(ctx,
		"INSERT INTO public.browser_sessions (user_id,secret_hash,persistent,expires_at) VALUES($1,$2,$3,statement_timestamp()+($4::int*interval '1 second')) RETURNING id,created_at,expires_at,persistent",
		account.ID, digest[:], persistent, int(ttl/time.Second)).Scan(&info.ID, &info.CreatedAt, &info.ExpiresAt, &info.Persistent)
	if err != nil {
		return account, info, "", err
	}
	if err = tx.QueryRow(ctx, "UPDATE public.users SET last_login_at=statement_timestamp() WHERE id=$1 RETURNING last_login_at", account.ID).Scan(&account.LastLoginAt); err != nil {
		return account, info, "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return BrowserAccount{}, BrowserSessionInfo{}, "", err
	}
	return account, info, base64.RawURLEncoding.EncodeToString(key[:]), nil
}

func rollbackBrowser(ctx context.Context, tx pgx.Tx) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = tx.Rollback(cleanup)
}

func (a *BrowserSessions) Authenticate(ctx context.Context, secret string) (BrowserPrincipal, error) {
	var p BrowserPrincipal
	digest, err := browserDigest(secret)
	if err != nil {
		return p, err
	}
	err = a.pool.QueryRow(ctx, "SELECT s.user_id,s.id FROM public.browser_sessions s JOIN public.users u ON u.id=s.user_id WHERE s.secret_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>statement_timestamp() AND NOT u.is_disabled", digest).Scan(&p.UserID, &p.DeviceSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrUnauthorized
	}
	return p, err
}

func (a *BrowserSessions) Account(ctx context.Context, p BrowserPrincipal) (BrowserAccount, error) {
	var u BrowserAccount
	err := a.pool.QueryRow(ctx, "SELECT id,username,display_name,role,created_at,last_login_at FROM public.users WHERE id=$1 AND NOT is_disabled", p.UserID).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &u.CreatedAt, &u.LastLoginAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BrowserAccount{}, ErrUnauthorized
	}
	return u, err
}

// Revoke is intentionally idempotent and does not disclose target ownership.
func (a *BrowserSessions) Revoke(ctx context.Context, p BrowserPrincipal, id uuid.UUID) error {
	if p.UserID == uuid.Nil || p.DeviceSessionID == uuid.Nil {
		return ErrUnauthorized
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = a.lockActor(ctx, tx, p, false); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE public.browser_sessions SET revoked_at=statement_timestamp() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL", id, p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RevokeSelf idempotently revokes the caller's own authenticated session so
// concurrent logout requests for the same session both settle cleanly with 204
// without weakening lockActor for other endpoints.
func (a *BrowserSessions) RevokeSelf(ctx context.Context, p BrowserPrincipal) error {
	if p.UserID == uuid.Nil || p.DeviceSessionID == uuid.Nil {
		return ErrUnauthorized
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	var disabled bool
	err = tx.QueryRow(ctx, "SELECT is_disabled FROM public.users WHERE id=$1 FOR UPDATE", p.UserID).Scan(&disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if disabled {
		return ErrUnauthorized
	}
	var alreadyInactive bool
	err = tx.QueryRow(ctx, "SELECT (revoked_at IS NOT NULL OR expires_at<=statement_timestamp()) FROM public.browser_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE", p.DeviceSessionID, p.UserID).Scan(&alreadyInactive)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if alreadyInactive {
		return nil
	}
	if _, err = tx.Exec(ctx, "UPDATE public.browser_sessions SET revoked_at=statement_timestamp() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL", p.DeviceSessionID, p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *BrowserSessions) RevokeAll(ctx context.Context, p BrowserPrincipal) error {
	if p.UserID == uuid.Nil || p.DeviceSessionID == uuid.Nil {
		return ErrUnauthorized
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = a.lockActor(ctx, tx, p, false); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE public.browser_sessions SET revoked_at=statement_timestamp() WHERE user_id=$1 AND revoked_at IS NULL", p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// List excludes expired/revoked sessions and provides an exclusive page cursor.
// UUID ordering gives a stable traversal with no timestamp ties.
func (a *BrowserSessions) List(ctx context.Context, p BrowserPrincipal, after uuid.UUID) ([]BrowserSessionInfo, error) {
	if p.UserID == uuid.Nil || p.DeviceSessionID == uuid.Nil {
		return nil, ErrUnauthorized
	}
	rows, err := a.pool.Query(ctx, "SELECT id,created_at,expires_at,persistent FROM public.browser_sessions WHERE user_id=$1 AND id>$2 AND revoked_at IS NULL AND expires_at>statement_timestamp() ORDER BY id LIMIT $3", p.UserID, after, browserSessionLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BrowserSessionInfo, 0)
	for rows.Next() {
		var i BrowserSessionInfo
		if err = rows.Scan(&i.ID, &i.CreatedAt, &i.ExpiresAt, &i.Persistent); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Prune removes old rows in bounded batches. Callers should schedule and
// observe it as maintenance, not rely on it for authentication or expiry.
func (a *BrowserSessions) Prune(ctx context.Context, batch int) (int64, error) {
	if batch < 1 || batch > 1000 {
		return 0, fmt.Errorf("v2 prune batch must be 1–1000")
	}
	tag, err := a.pool.Exec(ctx, "WITH old AS (SELECT id FROM public.browser_sessions WHERE expires_at<=statement_timestamp() OR (revoked_at IS NOT NULL AND revoked_at<=statement_timestamp()-interval '24 hours') ORDER BY expires_at,id LIMIT $1 FOR UPDATE SKIP LOCKED) DELETE FROM public.browser_sessions USING old WHERE browser_sessions.id=old.id", batch)
	return tag.RowsAffected(), err
}

// RunPruning performs a bounded batch per tick and joins through ctx. A failed
// cleanup never relaxes expiry or changes an authentication result.
func (a *BrowserSessions) RunPruning(ctx context.Context, interval time.Duration, observe func(error)) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			q, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, err := a.Prune(q, 200)
			cancel()
			if ctx.Err() == nil && observe != nil {
				observe(err)
			}
		}
	}
}
