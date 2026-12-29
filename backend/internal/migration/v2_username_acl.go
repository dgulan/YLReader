package migration

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SetV2UsernameACL changes only the column ACL. Neither the schema nor its
// migration ledger is changed, so the same database can run the previous App.
// Only the existing nonprivileged database owner can enable or undo the grant.
func SetV2UsernameACL(ctx context.Context, db Beginner, expected uuid.UUID, enable bool) error {
	if expected == uuid.Nil {
		return errors.New("expected v2 instance UUID required")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	if _, err = tx.Exec(ctx, "SELECT pg_catalog.set_config('lock_timeout','5s',true)"); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock(7931461250613)"); err != nil {
		return err
	}
	var roles, marker bool
	if err = tx.QueryRow(ctx, v2RoleAndMarker).Scan(&roles, &marker); err != nil {
		return err
	}
	if !roles || !marker {
		return errors.New("v2 migrator and app identity required")
	}
	i, err := CheckV2(ctx, tx)
	if err != nil {
		return err
	}
	if i.InstanceID != expected.String() {
		return errors.New("v2 instance does not match expected identity")
	}
	if err = applyUsernameACL(ctx, tx, enable); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Caller holds the V2 migration lock and has checked roles and schema identity.
func applyUsernameACL(ctx context.Context, tx pgx.Tx, enable bool) error {
	var err error
	query := "REVOKE UPDATE (username) ON public.users FROM ylreader_app"
	if enable {
		query = "GRANT UPDATE (username) ON public.users TO ylreader_app"
	}
	if _, err = tx.Exec(ctx, query); err != nil {
		return err
	}
	var allowed bool
	if err = tx.QueryRow(ctx, "SELECT pg_catalog.has_column_privilege('ylreader_app','public.users','username','UPDATE')").Scan(&allowed); err != nil {
		return err
	}
	if allowed != enable {
		return errors.New("v2 app username ACL did not reach expected state")
	}
	return nil
}
