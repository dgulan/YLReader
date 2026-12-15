package migration

import (
	"context"
	"errors"
	"time"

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

// WatchV2Lease monitors the dedicated session, not a replacement from the pool.
// No auto-reacquire: after identity loss the process must drain and restart.
func WatchV2Lease(ctx context.Context, conn *pgx.Conn) error {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		q, cancel := context.WithTimeout(ctx, 2*time.Second)
		var held bool
		e := conn.QueryRow(q, "SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_locks WHERE locktype='advisory' AND pid=pg_backend_pid() AND classid=$1 AND objid=$2 AND objsubid=1 AND mode='ShareLock' AND granted)", uint32(V2MaintenanceLock>>32), uint32(V2MaintenanceLock&0xffffffff)).Scan(&held)
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if e != nil || !held {
			return errors.New("v2 database maintenance lease lost")
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return nil
		}
	}
}
