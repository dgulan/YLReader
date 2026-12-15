package migration

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// V2MaintenanceLock also coordinates with the existing v2 migration sequence.
// The App keeps a shared session lock; owner-only maintenance uses exclusive.
const V2MaintenanceLock int64 = 7931461250613

func V2Lease(ctx context.Context, conn *pgx.Conn, exclusive bool) error {
	query := "SELECT pg_catalog.pg_try_advisory_lock_shared($1)"
	if exclusive {
		query = "SELECT pg_catalog.pg_try_advisory_lock($1)"
	}
	var acquired bool
	if conn.QueryRow(ctx, query, V2MaintenanceLock).Scan(&acquired) != nil || !acquired {
		return errors.New("v2 database maintenance lock unavailable")
	}
	return nil
}
