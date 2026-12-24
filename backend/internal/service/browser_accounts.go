package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrAccountInput      = errors.New("invalid account input")
	ErrAccountDenied     = errors.New("account operation denied")
	ErrAccountConflict   = errors.New("account exists")
	ErrRenameUnavailable = errors.New("account rename not enabled")
	ErrAccountTarget     = errors.New("account or instance mismatch")
)
var managedUsername = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$")

// ValidManagedPassword applies only to newly set browser account passwords.
func ValidManagedPassword(s string) bool {
	if len(s) < 8 || len(s) > 256 || !utf8.ValidString(s) || strings.ContainsAny(s, "\x00\r\n") {
		return false
	}
	if utf8.RuneCountInString(s) < 8 {
		return false
	}
	var upper, lower, digit bool
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= '0' && c <= '9':
			digit = true
		}
	}
	return upper && lower && digit
}
func (a *BrowserSessions) hashManaged(ctx context.Context, old, current, next string) (string, error) {
	if !ValidManagedPassword(next) {
		return "", ErrAccountInput
	}
	if err := a.verify.Acquire(ctx, 1); err != nil {
		return "", err
	}
	defer a.verify.Release(1)
	if old != "" {
		ok, err := VerifyPassword(old, current)
		if err != nil || !ok {
			return "", ErrInvalidCredentials
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	h, err := HashPassword(next)
	if err == nil {
		err = ctx.Err()
	}
	return h, err
}
func (a *BrowserSessions) lockActor(ctx context.Context, tx pgx.Tx, p BrowserPrincipal, admin bool) (string, error) {
	var h, role string
	var disabled bool
	var lockedSession uuid.UUID
	err := tx.QueryRow(ctx, "SELECT password_hash,role,is_disabled FROM public.users WHERE id=$1 FOR UPDATE", p.UserID).Scan(&h, &role, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if disabled {
		return "", ErrUnauthorized
	}
	err = tx.QueryRow(ctx, "SELECT id FROM public.browser_sessions WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at>statement_timestamp() FOR UPDATE", p.DeviceSessionID, p.UserID).Scan(&lockedSession)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnauthorized
	}
	if err != nil {
		return "", err
	}
	if admin && role != "admin" {
		return "", ErrAccountDenied
	}
	return h, nil
}
func (a *BrowserSessions) ChangePassword(ctx context.Context, p BrowserPrincipal, current, next string) error {
	if len(current) == 0 || len(current) > 256 || current == next || !ValidManagedPassword(next) {
		return ErrAccountInput
	}
	var old string
	err := a.pool.QueryRow(ctx, "SELECT password_hash FROM public.users WHERE id=$1 AND NOT is_disabled", p.UserID).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	hash, err := a.hashManaged(ctx, old, current, next)
	if err != nil {
		return err
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	locked, err := a.lockActor(ctx, tx, p, false)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(locked), []byte(old)) != 1 {
		return ErrUnauthorized
	}
	if _, err = tx.Exec(ctx, "UPDATE public.users SET password_hash=$1 WHERE id=$2", hash, p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RenameOwnAccount does not change the UUID, credentials or role. Locking the
// same user and session rows as password changes makes the rename and device
// revocation a single transaction, serialized against authentication.
func (a *BrowserSessions) RenameOwnAccount(ctx context.Context, p BrowserPrincipal, current, name string) error {
	if len(current) == 0 || len(current) > 256 || !managedUsername.MatchString(name) {
		return ErrAccountInput
	}
	var old string
	err := a.pool.QueryRow(ctx, "SELECT password_hash FROM public.users WHERE id=$1 AND NOT is_disabled", p.UserID).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if err = a.verify.Acquire(ctx, 1); err != nil {
		return err
	}
	ok, verifyErr := VerifyPassword(old, current)
	a.verify.Release(1)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if verifyErr != nil || !ok {
		return ErrInvalidCredentials
	}

	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	locked, err := a.lockActor(ctx, tx, p, false)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(locked), []byte(old)) != 1 {
		return ErrUnauthorized
	}

	changed, err := tx.Exec(ctx, "UPDATE public.users SET username=$1 WHERE id=$2 AND lower(username)<>lower($1)", name, p.UserID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505" && (pgErr.ConstraintName == "users_username_key" || pgErr.ConstraintName == "ux_users_username_lower"):
			return ErrAccountConflict
		case pgErr.Code == "42501":
			return ErrRenameUnavailable
		}
	}
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		return ErrAccountInput
	}
	if _, err = tx.Exec(ctx, "UPDATE public.browser_sessions SET revoked_at=statement_timestamp() WHERE user_id=$1 AND revoked_at IS NULL", p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateOwnCredentials changes either or both credentials atomically, then
// revokes the previous sessions. Legacy single-field entry points stay intact.
func (a *BrowserSessions) UpdateOwnCredentials(ctx context.Context, p BrowserPrincipal, current, name, next string) error {
	if len(current) == 0 || len(current) > 256 || (name == "" && next == "") ||
		(name != "" && !managedUsername.MatchString(name)) ||
		(next != "" && (current == next || !ValidManagedPassword(next))) {
		return ErrAccountInput
	}
	var old string
	err := a.pool.QueryRow(ctx, "SELECT password_hash FROM public.users WHERE id=$1 AND NOT is_disabled", p.UserID).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	hash, err := func() (string, error) {
		if err := a.verify.Acquire(ctx, 1); err != nil {
			return "", err
		}
		defer a.verify.Release(1)
		ok, err := VerifyPassword(old, current)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil || !ok {
			return "", ErrInvalidCredentials
		}
		if next == "" {
			return "", nil
		}
		h, err := HashPassword(next)
		if err == nil {
			err = ctx.Err()
		}
		return h, err
	}()
	if err != nil {
		return err
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	locked, err := a.lockActor(ctx, tx, p, false)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(locked), []byte(old)) != 1 {
		return ErrUnauthorized
	}
	if name != "" {
		changed, err := tx.Exec(ctx, "UPDATE public.users SET username=$1 WHERE id=$2 AND lower(username)<>lower($1)", name, p.UserID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch {
			case pgErr.Code == "23505" && (pgErr.ConstraintName == "users_username_key" || pgErr.ConstraintName == "ux_users_username_lower"):
				return ErrAccountConflict
			case pgErr.Code == "42501":
				return ErrRenameUnavailable
			}
		}
		if err != nil {
			return err
		}
		if changed.RowsAffected() != 1 {
			return ErrAccountInput
		}
	}
	if next != "" {
		if _, err = tx.Exec(ctx, "UPDATE public.users SET password_hash=$1 WHERE id=$2", hash, p.UserID); err != nil {
			return err
		}
	}
	// The existing password-update trigger already revokes sessions; this
	// idempotent statement also covers rename-only calls in the same transaction.
	if _, err = tx.Exec(ctx, "UPDATE public.browser_sessions SET revoked_at=statement_timestamp() WHERE user_id=$1 AND revoked_at IS NULL", p.UserID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type ManagedAccount struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
	Disabled bool      `json:"disabled"`
}

func (a *BrowserSessions) CreateOrdinary(ctx context.Context, p BrowserPrincipal, name, password string) (ManagedAccount, error) {
	var row ManagedAccount
	if !managedUsername.MatchString(name) || !ValidManagedPassword(password) {
		return row, ErrAccountInput
	}
	actor, err := a.Account(ctx, p)
	if err != nil {
		return row, err
	}
	if actor.Role != "admin" {
		return row, ErrAccountDenied
	}
	h, err := a.hashManaged(ctx, "", "", password)
	if err != nil {
		return row, err
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return row, err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = a.lockActor(ctx, tx, p, true); err != nil {
		return row, err
	}
	err = tx.QueryRow(ctx, "INSERT INTO public.users (username,password_hash,role) VALUES ($1,$2,'user') RETURNING id,username,is_disabled", name, h).Scan(&row.ID, &row.Username, &row.Disabled)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ManagedAccount{}, ErrAccountConflict
	}
	if err != nil {
		return ManagedAccount{}, err
	}
	return row, tx.Commit(ctx)
}
func (a *BrowserSessions) ListOrdinary(ctx context.Context, p BrowserPrincipal, after uuid.UUID) ([]ManagedAccount, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = a.lockActor(ctx, tx, p, true); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, "SELECT id,username,is_disabled FROM public.users WHERE role='user' AND ($1::uuid='00000000-0000-0000-0000-000000000000'::uuid OR id>$1) ORDER BY id LIMIT 50", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ManagedAccount, 0)
	for rows.Next() {
		var row ManagedAccount
		if err = rows.Scan(&row.ID, &row.Username, &row.Disabled); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}
func (a *BrowserSessions) SetOrdinaryDisabled(ctx context.Context, p BrowserPrincipal, target uuid.UUID, disabled bool) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	if _, err = a.lockActor(ctx, tx, p, true); err != nil {
		return err
	}
	n, err := tx.Exec(ctx, "UPDATE public.users SET is_disabled=$1 WHERE id=$2 AND role='user'", disabled, target)
	if err != nil {
		return err
	}
	if n.RowsAffected() != 1 {
		return ErrAccountTarget
	}
	return tx.Commit(ctx)
}

// ResetPassword is used only by the host administrator CLI. No HTTP route.
func (a *BrowserSessions) ResetPassword(ctx context.Context, instance, target uuid.UUID, username, next string) error {
	if instance == uuid.Nil || target == uuid.Nil || len(username) == 0 || len(username) > 256 || !ValidManagedPassword(next) {
		return ErrAccountInput
	}
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return err
	}
	defer rollbackBrowser(ctx, tx)
	var valid bool
	err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.product_database_identity WHERE singleton AND instance_id=$1 AND schema_family='ylreader-v2' AND NOT restore_pending AND current_user='ylreader_app' AND current_database()='ylreader_v2' AND NOT pg_is_in_recovery())", instance).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrAccountTarget
	}
	var old string
	err = tx.QueryRow(ctx, "SELECT password_hash FROM public.users WHERE id=$1 AND username=$2 AND NOT is_disabled FOR UPDATE", target, username).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAccountTarget
	}
	if err != nil {
		return err
	}
	if err = a.verify.Acquire(ctx, 1); err != nil {
		return err
	}
	same, err := VerifyPassword(old, next)
	a.verify.Release(1)
	if err != nil {
		return err
	}
	if same {
		return ErrAccountInput
	}
	hash, err := a.hashManaged(ctx, "", "", next)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "UPDATE public.users SET password_hash=$1 WHERE id=$2", hash, target); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
