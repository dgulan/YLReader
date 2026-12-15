package migration

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
)

// Protect the narrow semantics the product actually depends on: ETag bumps on
// book/source edits and session revocation on account changes. These witnesses
// are derived from the immutable v2 baseline on the supported PostgreSQL major
// (16), not from the installed database. This is not a general catalog diff.
type v2TriggerWitness struct{ ddl, body string }

func v2CheckCriticalTriggers(ctx context.Context, db Database) error {
	expected := map[string]v2TriggerWitness{
		"trg_books_version":                 {"8743b74ff88c480976231a4bcf22d6ac236c9fe6c99ed417132ef2437ef70809", "f5ea0935abbafa5e9f40b6a170fd355a0d5707a23f684fc691e6626901a65b89"},
		"trg_sources_version":               {"c3962aa0442fd8ab851063cc07ce15915e1e3d03525d04266a49609e00e3e9d9", "f5ea0935abbafa5e9f40b6a170fd355a0d5707a23f684fc691e6626901a65b89"},
		"trg_users_revoke_browser_sessions": {"99b9ec9fe203a112156b0cd532710b99c7512cf7e15316650da07aca09acb3f4", "5d6b9bc8d9054aa7e2fa73da5407ce89d9e7e7051549aac5c80a59b96f12f092"},
	}
	rows, err := db.Query(ctx, v2CriticalTriggerQuery)
	if err != nil {
		return fmt.Errorf("v2 critical trigger metadata unavailable: %w", err)
	}
	defer rows.Close()
	seen := make(map[string]bool, len(expected))
	for rows.Next() {
		var name, ddl, body string
		var configurationOK bool
		if err := rows.Scan(&name, &ddl, &body, &configurationOK); err != nil {
			return err
		}
		want, known := expected[name]
		// Qualification depends on the caller's search_path; catalog predicates
		// already pin both relations and functions to the trusted public namespace.
		ddl = strings.NewReplacer(" ON public.", " ON ", " FUNCTION public.", " FUNCTION ").Replace(ddl)
		sum := func(v string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(v))) }
		if !known || seen[name] || !configurationOK || sum(ddl) != want.ddl || sum(body) != want.body {
			return errors.New("v2 critical trigger contract mismatch")
		}
		seen[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(seen) != len(expected) {
		return errors.New("v2 critical trigger missing, disabled or unsupported")
	}
	return nil
}

const v2CriticalTriggerQuery = `SELECT t.tgname, pg_catalog.pg_get_triggerdef(t.oid), p.prosrc,
 CASE WHEN t.tgname='trg_users_revoke_browser_sessions'
 THEN p.proconfig = ARRAY['search_path=pg_catalog, public']::text[]
 ELSE p.proconfig IS NULL END
 FROM pg_catalog.pg_trigger t
 JOIN pg_catalog.pg_class c ON c.oid=t.tgrelid
 JOIN pg_catalog.pg_proc p ON p.oid=t.tgfoid
 JOIN pg_catalog.pg_language l ON l.oid=p.prolang
 WHERE c.relnamespace='public'::pg_catalog.regnamespace
 AND p.pronamespace='public'::pg_catalog.regnamespace
 AND NOT t.tgisinternal AND t.tgenabled='O'
 AND l.lanname='plpgsql' AND NOT p.prosecdef AND p.pronargs=0
 AND p.prorettype='pg_catalog.trigger'::pg_catalog.regtype
 AND ((c.relname='books' AND t.tgname='trg_books_version' AND p.proname='bump_row_version')
   OR (c.relname='book_sources' AND t.tgname='trg_sources_version' AND p.proname='bump_row_version')
   OR (c.relname='users' AND t.tgname='trg_users_revoke_browser_sessions'
    AND p.proname='revoke_browser_sessions_on_account_change'))`
