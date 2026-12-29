package migration

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"time"
)

//go:embed v2_001_initial.sql
var v2Baseline string

type v2Step struct {
	name, sql string
}

// This sequence is the source of truth for new installs and later upgrades.
// Once released, a step is immutable; only append a new named step.
func v2Steps() []v2Step { return []v2Step{{"baseline_v2", v2Baseline}} }

func (s v2Step) entry(index int) Entry {
	return Entry{int64(index + 1), s.name, fmt.Sprintf("%x", sha256.Sum256([]byte(s.sql)))}
}

// Query is deliberately fully qualified. legacy Status remains separate for the
// historical v1-only entry points and backup witnesses.
func v2ReadLedger(ctx context.Context, db Database) ([]Entry, error) {
	rows, err := db.Query(ctx,
		"SELECT version,name,checksum FROM public.schema_migrations ORDER BY version LIMIT $1", len(v2Steps())+2)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Version, &e.Name, &e.Checksum); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func v2Prefix(entries []Entry, steps []v2Step) error {
	if len(entries) > len(steps) {
		return errors.New("v2 migration ledger exceeds known version")
	}
	for i, e := range entries {
		if e != steps[i].entry(i) {
			return fmt.Errorf("v2 ledger version/name/checksum mismatch at position %d", i+1)
		}
	}
	return nil
}

type V2Identity struct {
	InstanceID string
}

func v2Identity(ctx context.Context, db Database) (V2Identity, error) {
	rows, err := db.Query(ctx, "SELECT instance_id::text FROM public.product_database_identity WHERE singleton AND schema_family='ylreader-v2' AND NOT restore_pending")
	if err != nil {
		return V2Identity{}, err
	}
	defer rows.Close()
	var i V2Identity
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return i, err
		}
		return i, errors.New("v2 instance identity missing or restore pending")
	}
	if err := rows.Scan(&i.InstanceID); err != nil {
		return V2Identity{}, err
	}
	if rows.Next() {
		return V2Identity{}, errors.New("non-unique v2 identity")
	}
	return i, rows.Err()
}

// CheckV2 is a read-only startup check for the new database family.
func CheckV2(ctx context.Context, db Database) (V2Identity, error) {
	return checkV2(ctx, db, v2Steps())
}

func checkV2(ctx context.Context, db Database, steps []v2Step) (V2Identity, error) {
	entries, err := v2ReadLedger(ctx, db)
	if err != nil {
		return V2Identity{}, fmt.Errorf("v2 ledger unavailable: %w", err)
	}
	if err = v2Prefix(entries, steps); err != nil {
		return V2Identity{}, err
	}
	if len(entries) != len(steps) {
		return V2Identity{}, errors.New("v2 migration required")
	}
	i, err := v2Identity(ctx, db)
	if err != nil {
		return V2Identity{}, err
	}
	rows, err := db.Query(ctx, "SELECT v.progress_char_offset,v.progress_version,s.id FROM public.v_bookshelf v CROSS JOIN public.browser_sessions s LIMIT 0")
	if err != nil {
		return V2Identity{}, fmt.Errorf("v2 app schema projection unavailable: %w", err)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return V2Identity{}, err
	}
	if err := v2CheckCriticalTriggers(ctx, db); err != nil {
		return V2Identity{}, err
	}
	return i, nil
}

// UpV2 applies only the trusted v2 sequence. It does not adopt a v1 database,
// reset a previous install, or repair a nonempty database missing its ledger.
func UpV2(ctx context.Context, db Beginner) error { return runV2(ctx, db, v2Steps(), "5s") }

// UpV2WithFreshUsernameACL grants only during the initial empty-database
// transaction. Reapplying the GUI template must never undo an explicit REVOKE.
func UpV2WithFreshUsernameACL(ctx context.Context, db Beginner) error {
	return migrateV2(ctx, db, v2Steps(), "5s", true)
}

func runV2(ctx context.Context, db Beginner, steps []v2Step, lockTimeout string) error {
	return migrateV2(ctx, db, steps, lockTimeout, false)
}

func migrateV2(ctx context.Context, db Beginner, steps []v2Step, lockTimeout string, freshUsernameACL bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		cleanup, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = tx.Rollback(cleanup)
	}()
	if _, err = tx.Exec(ctx, "SELECT pg_catalog.set_config('lock_timeout',$1,true),pg_catalog.set_config('statement_timeout','45s',true)", lockTimeout); err != nil {
		return err
	}
	// Same advisory lock namespace as the existing migrator. Recheck all facts
	// after admission so concurrent initializers cannot race the ledger.
	if _, err = tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock(7931461250613)"); err != nil {
		return fmt.Errorf("v2 migration lock: %w", err)
	}
	var properRoles, marker bool
	if err = tx.QueryRow(ctx, v2RoleAndMarker).Scan(&properRoles, &marker); err != nil {
		return err
	}
	if !properRoles {
		return errors.New("v2 requires a nonprivileged database owner migrator and a separate unprivileged app role")
	}
	if _, err = tx.Exec(ctx, "SET LOCAL search_path=public,pg_catalog"); err != nil {
		return err
	}
	var entries []Entry
	if marker {
		entries, err = v2ReadLedger(ctx, tx)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return errors.New("unrecognized empty v2 ledger in nonempty database")
		}
		if err = v2Prefix(entries, steps); err != nil {
			return err
		}
		if _, err = v2Identity(ctx, tx); err != nil {
			return err
		}
	} else {
		var empty bool
		if err = tx.QueryRow(ctx, v2FreshCheck).Scan(&empty); err != nil {
			return err
		}
		if !empty {
			return errors.New("v2 installation requires a dedicated empty database; refusing to adopt unknown objects")
		}
	}
	for k := len(entries); k < len(steps); k++ {
		if _, err = tx.Exec(ctx, steps[k].sql); err != nil {
			return fmt.Errorf("v2 step %d: %w", k+1, err)
		}
		e := steps[k].entry(k)
		if _, err = tx.Exec(ctx, "INSERT INTO public.schema_migrations(version,name,checksum) VALUES($1,$2,$3)", e.Version, e.Name, e.Checksum); err != nil {
			return err
		}
	}
	if _, err = checkV2(ctx, tx, steps); err != nil {
		return err
	}
	if !marker && freshUsernameACL {
		if err = applyUsernameACL(ctx, tx, true); err != nil {
			return fmt.Errorf("fresh username ACL: %w", err)
		}
	}
	return tx.Commit(ctx)
}

const v2RoleAndMarker = "SELECT " +
	"current_user=session_user AND current_user='ylreader_migrator' AND " +
	"(pg_catalog.pg_get_userbyid(d.datdba)=current_user) AND " +
	"NOT a.rolsuper AND NOT a.rolcreatedb AND NOT a.rolcreaterole AND NOT a.rolreplication AND NOT a.rolbypassrls AND " +
	"COALESCE((SELECT b.rolcanlogin AND NOT b.rolsuper AND NOT b.rolcreatedb AND NOT b.rolcreaterole AND NOT b.rolreplication AND NOT b.rolbypassrls " +
	"AND NOT pg_catalog.has_database_privilege(b.oid,d.oid,'CREATE') " +
	"AND NOT pg_catalog.has_schema_privilege(b.oid,'public','CREATE') " +
	"AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members m WHERE m.member=b.oid) " +
	"FROM pg_catalog.pg_roles b WHERE b.rolname='ylreader_app'), false), " +
	"pg_catalog.to_regclass('public.schema_migrations') IS NOT NULL " +
	"FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles a ON a.rolname=current_user WHERE d.datname=current_database()"

const v2FreshCheck = "SELECT " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname NOT IN ('pg_catalog','information_schema','pg_toast','public')) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_extension WHERE extname<>'plpgsql') AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class WHERE relnamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_proc WHERE pronamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_type WHERE typnamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_collation WHERE collnamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_operator WHERE oprnamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_constraint WHERE connamespace='public'::pg_catalog.regnamespace) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_event_trigger) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_foreign_server) AND " +
	"NOT EXISTS(SELECT 1 FROM pg_catalog.pg_largeobject_metadata)"
