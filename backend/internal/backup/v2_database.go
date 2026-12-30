package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/migration"
	headercrypto "yreader/backend/internal/pkg/crypto"
)

type v2Table struct{ name, order string }

// Foreign-key order is explicit. Unclassified relations reject instead of
// guessing which of an unknown schema's rows may be portable.
var v2Tables = []v2Table{
	{"users", "id"}, {"app_settings", "user_id,key"}, {"book_sources", "id"},
	{"books", "id"}, {"book_source_mappings", "id"}, {"chapters", "id"},
	{"reading_progress", "id"}, {"chapter_source_overrides", "id"}, {"bookmarks", "id"},
	{"replace_rules", "id"}, {"source_failures", "id"},
}
var v2Excluded = []string{"browser_sessions", "jobs", "product_database_identity", "schema_migrations"}
var v2Sequences = []string{"chapters_id_seq", "source_failures_id_seq"}
var v2States = []string{"queued", "running", "succeeded", "failed", "canceled"}

type v2JobRef struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func v2HexHash(x string) bool {
	b, e := hex.DecodeString(x)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == x
}

func v2ValidManifest(m v2Manifest) bool {
	if !v2HexHash(m.Ledger) || !v2HexHash(m.Catalog) || len(m.Sequences) != len(v2Sequences) || len(m.Excluded) != len(v2Excluded) || len(m.Jobs) > len(v2States) || len(m.JobReferences) > 25000 {
		return false
	}
	for _, s := range v2Sequences {
		if m.Sequences[s] <= 0 {
			return false
		}
	}
	for _, x := range v2Excluded {
		n, ok := m.Excluded[x]
		if !ok || n < 0 {
			return false
		}
	}
	ns := map[string]int64{}
	for _, r := range m.JobReferences {
		if !validV2ID(r.ID) || !slices.Contains(v2States, r.Status) {
			return false
		}
		ns[r.Status]++
	}
	if len(m.Jobs) != len(ns) || m.Excluded["jobs"] != int64(len(m.JobReferences)) {
		return false
	}
	for k, n := range m.Jobs {
		if ns[k] != n {
			return false
		}
	}
	for i, r := range m.JobReferences {
		if i > 0 && m.JobReferences[i-1].ID >= r.ID {
			return false
		}
	}
	for i, k := range m.HeaderKeys {
		if !kidName.MatchString(k) || i > 0 && m.HeaderKeys[i-1] >= k {
			return false
		}
	}
	needed := map[string]bool{}
	for _, t := range v2Tables {
		needed["db/"+t.name] = true
	}
	for i, a := range m.Entries {
		if (i > 0 && m.Entries[i-1].Name >= a.Name) || a.Size < 0 || a.Size > v2MaxBytes || a.Rows < 0 || !v2HexHash(a.SHA) {
			return false
		}
		if needed[a.Name] {
			delete(needed, a.Name)
			continue
		}
		if !strings.HasPrefix(a.Name, "object/") || !v2ObjectName.MatchString(strings.TrimPrefix(a.Name, "object/")) || a.Rows != 0 {
			return false
		}
	}
	return len(needed) == 0
}

func v2Owner(ctx context.Context, c *pgx.Conn) error {
	var yes bool
	e := c.QueryRow(ctx, `SELECT current_user=session_user AND current_user='ylreader_migrator'
 AND pg_get_userbyid(d.datdba)=current_user AND NOT r.rolsuper AND NOT r.rolcreatedb AND NOT r.rolcreaterole
 AND NOT r.rolreplication AND NOT r.rolbypassrls
 FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.rolname=current_user WHERE d.datname=current_database()`).Scan(&yes)
	if e != nil || !yes {
		return ErrV2Target
	}
	return nil
}

func V2ID(ctx context.Context, dsn string) (string, error) {
	c, e := v2Connect(ctx, dsn)
	if e != nil {
		return "", e
	}
	defer v2Close(c)
	if e = v2Owner(ctx, c); e != nil {
		return "", e
	}
	i, e := migration.CheckV2(ctx, c)
	if e != nil {
		return "", ErrV2Target
	}
	return i.InstanceID, nil
}
func v2Connect(ctx context.Context, dsn string) (*pgx.Conn, error) {
	cfg, e := pgx.ParseConfig(dsn)
	if e != nil || cfg == nil || cfg.Database == "" || cfg.User != "ylreader_migrator" || strings.Contains(cfg.Host, ",") {
		return nil, ErrV2Target
	}
	// Explicit targets, no connector fallback to any other host.
	if len(cfg.Fallbacks) != 0 {
		return nil, ErrV2Target
	}
	if cfg.ConnectTimeout <= 0 || cfg.ConnectTimeout > 5*time.Second {
		cfg.ConnectTimeout = 5 * time.Second
	}
	c, e := pgx.ConnectConfig(ctx, cfg)
	if e != nil {
		return nil, ErrV2Target
	}
	return c, nil
}
func v2Close(c *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.Close(ctx)
}

func v2Preflight(ctx context.Context, c *pgx.Conn, pin string) (migration.V2Identity, error) {
	var zero migration.V2Identity
	if !validV2ID(pin) {
		return zero, ErrV2Target
	}
	if e := v2Owner(ctx, c); e != nil {
		return zero, e
	}
	if e := migration.V2Lease(ctx, c, true); e != nil {
		return zero, e
	}
	id, e := migration.CheckV2(ctx, c)
	if e != nil || id.InstanceID != pin {
		return zero, ErrV2Target
	}
	// A legacy process that did not take the maintenance lease may not be live.
	var quiet bool
	e = c.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM pg_catalog.pg_stat_activity WHERE datname=current_database() AND usename='ylreader_app')`).Scan(&quiet)
	if e != nil || !quiet {
		return zero, errors.New("v2 maintenance requires the product processes to be stopped")
	}
	return id, nil
}

func v2RestoreLockSQL() string {
	tab := make([]string, 0, len(v2Tables)+3)
	tab = append(tab, "public.product_database_identity")
	for _, t := range v2Tables {
		tab = append(tab, "public."+t.name)
	}
	tab = append(tab, "public.browser_sessions", "public.jobs")
	return "LOCK TABLE " + strings.Join(tab, ",") + " IN EXCLUSIVE MODE NOWAIT"
}

const (
	defaultV2StatementTimeout = "90s"
	minV2StatementTimeoutMS   = int64(1000)
	maxV2StatementTimeoutMS   = int64(math.MaxInt32)
)

// v2StatementTimeoutSetting derives PostgreSQL statement_timeout from ctx's
// remaining deadline so operator --timeout values govern long COPY statements.
func v2StatementTimeoutSetting(ctx context.Context) string {
	deadline, ok := ctx.Deadline()
	if !ok {
		return defaultV2StatementTimeout
	}
	ms := time.Until(deadline).Milliseconds()
	if ms < minV2StatementTimeoutMS {
		ms = minV2StatementTimeoutMS
	}
	if ms > maxV2StatementTimeoutMS {
		ms = maxV2StatementTimeoutMS
	}
	return strconv.FormatInt(ms, 10) + "ms"
}

func v2BeginRestore(ctx context.Context, c *pgx.Conn) (pgx.Tx, error) {
	tx, e := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if e != nil {
		return nil, e
	}
	// Use utility SET LOCAL statements + LOCK TABLE before any SELECT so the
	// Repeatable Read snapshot is established strictly after exclusive table
	// locks are held on product_database_identity and all target tables.
	stmtTimeout := v2StatementTimeoutSetting(ctx)
	for _, stmt := range []string{
		`SET LOCAL search_path = pg_catalog, public`,
		`SET LOCAL lock_timeout = '2s'`,
		`SET LOCAL statement_timeout = '` + stmtTimeout + `'`,
		`SET LOCAL TimeZone = 'UTC'`,
		`SET LOCAL DateStyle = 'ISO, YMD'`,
	} {
		if _, e = tx.Exec(ctx, stmt); e != nil {
			v2Rollback(tx)
			return nil, e
		}
	}
	if _, e = tx.Exec(ctx, v2RestoreLockSQL()); e != nil {
		v2Rollback(tx)
		return nil, ErrV2Target
	}
	return tx, nil
}

func v2Begin(ctx context.Context, c *pgx.Conn) (pgx.Tx, error) {
	tx, e := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if e != nil {
		return nil, e
	}
	stmtTimeout := v2StatementTimeoutSetting(ctx)
	if _, e = tx.Exec(ctx, `SELECT pg_catalog.set_config('search_path','pg_catalog,public',true),pg_catalog.set_config('lock_timeout','2s',true),pg_catalog.set_config('statement_timeout',$1,true),pg_catalog.set_config('TimeZone','UTC',true),pg_catalog.set_config('DateStyle','ISO, YMD',true)`, stmtTimeout); e != nil {
		v2Rollback(tx)
		return nil, e
	}
	return tx, nil
}
func v2Rollback(t pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = t.Rollback(ctx)
}

func v2Catalog(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}) (map[string]string, string, string, error) {
	rows, e := q.Query(ctx, `SELECT c.relname,a.attname,pg_catalog.format_type(a.atttypid,a.atttypmod),a.attidentity::text,a.attgenerated::text,a.attnotnull
 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
 WHERE n.nspname='public' AND c.relkind IN ('r','p') ORDER BY c.relname,a.attnum`)
	if e != nil {
		return nil, "", "", ErrV2Target
	}
	names := map[string][]string{}
	sig := sha256.New()
	for rows.Next() {
		var t, col, typ, id, gen string
		var notNull bool
		if rows.Scan(&t, &col, &typ, &id, &gen, &notNull) != nil || gen != "" {
			rows.Close()
			return nil, "", "", ErrV2Target
		}
		names[t] = append(names[t], pgx.Identifier{col}.Sanitize())
		fmt.Fprintf(sig, "%q %q %q %q %t\n", t, col, typ, id, notNull)
	}
	e = rows.Err()
	rows.Close()
	if e != nil || len(names) != len(v2Tables)+len(v2Excluded) {
		return nil, "", "", ErrV2Target
	}
	for _, a := range v2Excluded {
		if len(names[a]) == 0 {
			return nil, "", "", ErrV2Target
		}
	}
	cols := map[string]string{}
	for _, t := range v2Tables {
		if len(names[t.name]) == 0 {
			return nil, "", "", ErrV2Target
		}
		cols[t.name] = strings.Join(names[t.name], ",")
	}
	var constraints, ledger string
	if q.QueryRow(ctx, `SELECT coalesce(string_agg(format('%I %s',con.conname,pg_catalog.pg_get_constraintdef(con.oid)),E'\n' ORDER BY con.conname, con.conrelid::regclass::text),'') FROM pg_catalog.pg_constraint con WHERE con.connamespace='public'::regnamespace`).Scan(&constraints) != nil ||
		q.QueryRow(ctx, `SELECT coalesce(string_agg(version||':'||name||':'||checksum,E'\n' ORDER BY version),'') FROM public.schema_migrations`).Scan(&ledger) != nil {
		return nil, "", "", ErrV2Target
	}
	fmt.Fprint(sig, constraints)
	return cols, hex.EncodeToString(sig.Sum(nil)), v2Hash([]byte(ledger)), nil
}

func v2CopyOut(ctx context.Context, c *pgx.Conn, t v2Table, columns string, out io.Writer) (int64, error) {
	sql := "COPY (SELECT " + columns + " FROM public." + t.name + " ORDER BY " + t.order + ") TO STDOUT WITH (FORMAT text, ENCODING 'UTF8')"
	tag, e := c.PgConn().CopyTo(ctx, out, sql)
	if e != nil {
		return 0, fmt.Errorf("v2 export failed on %s", t.name)
	}
	return tag.RowsAffected(), nil
}

func v2CollectHeaders(ctx context.Context, tx pgx.Tx, ring *headercrypto.Keyring) ([]string, error) {
	rr, e := tx.Query(ctx, `SELECT user_id,id,CASE WHEN octet_length(header::text)<=131072 THEN header::text ELSE NULL END FROM public.book_sources ORDER BY id`)
	if e != nil {
		return nil, ErrHeaderEnvelope
	}
	defer rr.Close()
	seen := map[string]bool{}
	for rr.Next() {
		var user, source uuid.UUID
		var raw *string
		if rr.Scan(&user, &source, &raw) != nil || raw == nil {
			return nil, ErrHeaderEnvelope
		}
		fields, e := strictHeaderObject([]byte(*raw), 128<<10)
		if e != nil {
			return nil, ErrHeaderEnvelope
		}
		if len(fields) == 0 {
			continue
		}
		var envelope string
		if len(fields) != 1 || json.Unmarshal(fields[headercrypto.EnvelopeKey], &envelope) != nil {
			return nil, ErrHeaderEnvelope
		}
		parts := strings.SplitN(envelope, ":", 3)
		if len(parts) != 3 || !kidName.MatchString(parts[1]) || ring == nil || !ring.HasKID(parts[1]) {
			return nil, ErrHeaderKey
		}
		if _, ok := seen[parts[1]]; !ok {
			seen[parts[1]] = true
		}
		checker, e := newHeaderVerifier([]string{parts[1]}, ring)
		if e != nil || checker.check(user, source, []byte(*raw)) != nil {
			return nil, ErrHeaderDecrypt
		}
	}
	if rr.Err() != nil {
		return nil, ErrHeaderEnvelope
	}
	k := make([]string, 0, len(seen))
	for x := range seen {
		k = append(k, x)
	}
	slices.Sort(k)
	return k, nil
}

func v2Capture(ctx context.Context, c *pgx.Conn, tx pgx.Tx, p *v2Payload, ring *headercrypto.Keyring) error {
	// Refuse concurrent direct database changes as well as active App.
	var locked []string
	for _, t := range v2Tables {
		locked = append(locked, "public."+t.name)
	}
	for _, t := range v2Excluded {
		locked = append(locked, "public."+t)
	}
	if _, e := tx.Exec(ctx, "LOCK TABLE "+strings.Join(locked, ",")+" IN SHARE MODE NOWAIT"); e != nil {
		return errors.New("v2 database writes are not quiescent")
	}
	cols, cat, ledger, e := v2Catalog(ctx, tx)
	if e != nil {
		return e
	}
	p.meta.Catalog = cat
	p.meta.Ledger = ledger
	if e = validateRestoreOwnership(ctx, tx); e != nil {
		return e
	}
	if p.meta.HeaderKeys, e = v2CollectHeaders(ctx, tx, ring); e != nil {
		return e
	}
	for _, t := range v2Tables {
		if p.storeTable != nil {
			entry, err := p.storeTable(t, cols[t.name])
			if err != nil {
				return err
			}
			p.meta.Entries = append(p.meta.Entries, entry)
			continue
		}

		b := &v2Buffer{limit: v2MaxBytes - p.size}
		n, e := v2CopyOut(ctx, c, t, cols[t.name], b)
		if e != nil {
			return e
		}
		if e = p.install("db/"+t.name, b.Bytes(), n); e != nil {
			return e
		}
	}
	for _, s := range v2Sequences {
		var n int64
		var called bool
		if tx.QueryRow(ctx, "SELECT last_value,is_called FROM public."+s).Scan(&n, &called) != nil || n <= 0 || n >= 1<<62 {
			return ErrV2Format
		}
		if called {
			n++
		}
		table := "chapters"
		if s == "source_failures_id_seq" {
			table = "source_failures"
		}
		var maxID int64
		if tx.QueryRow(ctx, "SELECT coalesce(max(id),0) FROM public."+table).Scan(&maxID) != nil || n <= maxID {
			return ErrV2Format
		}
		p.meta.Sequences[s] = n
	}
	for _, t := range v2Excluded {
		var n int64
		if tx.QueryRow(ctx, "SELECT count(*) FROM public."+t).Scan(&n) != nil {
			return ErrV2Format
		}
		p.meta.Excluded[t] = n
	}
	if p.storeJobs != nil {
		return p.storeJobs()
	}
	if p.meta.Excluded["jobs"] > 25000 {
		return ErrV2Format
	}
	rows, e := tx.Query(ctx, "SELECT id::text,status::text FROM public.jobs ORDER BY id")
	if e != nil {
		return ErrV2Format
	}
	defer rows.Close()
	for rows.Next() {
		var r v2JobRef
		if rows.Scan(&r.ID, &r.Status) != nil {
			return ErrV2Format
		}
		p.meta.JobReferences = append(p.meta.JobReferences, r)
		p.meta.Jobs[r.Status]++
	}
	return rows.Err()
}

func v2ApplyTables(ctx context.Context, c *pgx.Conn, tx pgx.Tx, p *v2Payload, cols map[string]string) error {
	want := map[string]v2Entry{}
	for _, a := range p.meta.Entries {
		want[a.Name] = a
	}
	for _, t := range v2Tables {
		name := "db/" + t.name
		sql := "COPY public." + t.name + " (" + cols[t.name] + ") FROM STDIN WITH (FORMAT text, ENCODING 'UTF8')"
		var input io.Reader = bytes.NewReader(p.data[name])
		var closeInput io.Closer
		if p.stage != nil {
			file, err := p.stage.Open(t.name)
			if err != nil {
				return ErrV2Format
			}
			input, closeInput = file, file
		}
		tag, e := c.PgConn().CopyFrom(ctx, input, sql)
		if closeInput != nil {
			if err := closeInput.Close(); e == nil {
				e = err
			}
		}
		if e != nil || tag.RowsAffected() != want[name].Rows {
			return fmt.Errorf("v2 restore rejected records in %s", t.name)
		}
	}
	for _, t := range v2Tables {
		a := want["db/"+t.name]
		h := sha256.New()
		n, e := v2CopyOut(ctx, c, t, cols[t.name], h)
		if e != nil || n != a.Rows || hex.EncodeToString(h.Sum(nil)) != a.SHA {
			return fmt.Errorf("v2 restored digest differs in %s", t.name)
		}
	}
	for _, s := range v2Sequences {
		n := p.meta.Sequences[s]
		table := "chapters"
		if s == "source_failures_id_seq" {
			table = "source_failures"
		}
		var max int64
		if tx.QueryRow(ctx, "SELECT coalesce(max(id),0) FROM public."+table).Scan(&max) != nil || n <= max {
			return ErrV2Format
		}
		if _, e := tx.Exec(ctx, fmt.Sprintf("ALTER SEQUENCE public.%s RESTART WITH %d", s, n)); e != nil {
			return ErrV2Format
		}
	}
	return validateRestoreOwnership(ctx, tx)
}
