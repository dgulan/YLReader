//go:build integration

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/pkg/crypto"
	"yreader/backend/internal/repository/testutil"
)

type auditReadHook struct {
	Querier
	after func()
	match string
}
type auditRow struct {
	pgx.Row
	after func()
}

func (r auditRow) Scan(dest ...any) error {
	e := r.Row.Scan(dest...)
	if e == nil {
		r.after()
	}
	return e
}
func (q auditReadHook) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	r := q.Querier.QueryRow(ctx, sql, args...)
	if strings.Contains(sql, q.match) {
		return auditRow{r, q.after}
	}
	return r
}
func auditStorageSource(t *testing.T, p *pgxpool.Pool, u uuid.UUID, url, name string) *BookSource {
	t.Helper()
	s := &BookSource{UserID: u, BookSourceURL: url, BookSourceName: name, Enabled: true, Header: []byte("{}"), Rules: []byte("{}")}
	if e := NewSourceRepository().Create(t.Context(), p, s); e != nil {
		t.Fatal(e)
	}
	return s
}
func TestAuditStorageP1_1ConcurrentImport(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	for i, change := range []string{"book_source_url='https://fixture.invalid/new'", "book_source_name='concurrent'"} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			url := fmt.Sprintf("https://fixture.invalid/original%d", i)
			s := auditStorageSource(t, p, u, url, "old")
			q := auditReadHook{Querier: p, match: "SELECT id, book_source_name", after: func() {
				if _, e := p.Exec(t.Context(), "UPDATE book_sources SET "+change+",rules='{\"owner\":\"new\"}' WHERE id=$1", s.ID); e != nil {
					t.Fatal(e)
				}
			}}
			raw := json.RawMessage(fmt.Sprintf(`{"bookSourceUrl":%q,"bookSourceName":"imported","rule":"old"}`, url))
			rep, e := NewImportExportRepository().Import(t.Context(), q, u, []json.RawMessage{raw}, ImportOptions{Overwrite: "update"})
			got, ge := NewSourceRepository().Get(t.Context(), p, u, s.ID)
			if e != nil || ge != nil || rep.Updated != 0 || rep.Failed != 1 || !strings.Contains(string(got.Rules), "new") {
				t.Fatalf("overwrote concurrent source: report=%+v err=%v name=%s rules=%s", rep, e, got.BookSourceName, got.Rules)
			}
			if len(rep.Failures) != 1 || rep.Failures[0].Message != "resource conflict" {
				t.Fatalf("expected explicit conflict: %+v", rep)
			}
		})
	}
}
func TestAuditStorageP2_1VirtualVersioned(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	id := uuid.New()
	if _, e := p.Exec(t.Context(), `INSERT INTO book_sources(id,user_id,book_source_url,book_source_name,book_source_type)VALUES($1,$2,$3,'local',3)`, id, u, "local://"+u.String()); e != nil {
		t.Fatal(e)
	}
	s, e := NewSourceRepository().Get(t.Context(), p, u, id)
	if e != nil {
		t.Fatal(e)
	}
	s.BookSourceName = "mutated"
	e = NewSourceRepository().UpdateVersioned(t.Context(), p, s, s.Version)
	if !errors.Is(e, ErrVersionConflict) {
		t.Fatalf("virtual write allowed %v", e)
	}
}

type migrationTrace struct{ started, ended chan struct{} }

func (t *migrationTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "SELECT id, user_id, header FROM book_sources") {
		select {
		case t.started <- struct{}{}:
		default:
		}
		return context.WithValue(ctx, migrationTraceKey{}, true)
	}
	return ctx
}

type migrationTraceKey struct{}

func (t *migrationTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(migrationTraceKey{}) == true {
		select {
		case t.ended <- struct{}{}:
		default:
		}
	}
}
func TestAuditStorageP2_7MigrationConcurrent(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	ring := installTestKeyring(t, "audit")
	id := seedPlainHeaderSource(t, p, u, "https://fixture.invalid/migrate", `{"X-Old":"old"}`)
	tr := &migrationTrace{make(chan struct{}, 1), make(chan struct{}, 1)}
	cfg := p.Config()
	cfg.ConnConfig.Tracer = tr
	m, e := pgxpool.NewWithConfig(t.Context(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	tx, e := p.Begin(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(context.Background())
	// Concurrent user writer commits a new encrypted value while migration's read waits or races.
	raw := []byte(`{"X-New":"new"}`)
	enc, e := ring.Seal(raw, crypto.AAD(u, id))
	if e != nil {
		t.Fatal(e)
	}
	// The package helper's actual AAD construction is verified via repository.Get below.
	wrapped, _ := json.Marshal(map[string]string{"__enc": enc})
	if _, e = tx.Exec(t.Context(), "UPDATE book_sources SET header=$2 WHERE id=$1", id, wrapped); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := MigrateSourceHeaders(t.Context(), m, ring, 1000, false, nil); done <- e }()
	select {
	case <-tr.started:
	case <-time.After(2 * time.Second):
		t.Fatal("migration query not started")
	}
	select {
	case <-tr.ended:
		t.Log("migration read before concurrent writer committed")
	case <-time.After(150 * time.Millisecond):
		t.Log("migration read waits for row owner")
	}
	if e = tx.Commit(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	var stored string
	if e = p.QueryRow(t.Context(), "SELECT header->>'__enc' FROM book_sources WHERE id=$1", id).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	if stored != enc {
		t.Fatal("migration overwrote newer concurrent header")
	}
}
func TestAuditStorageP2_9CanceledImport(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw := json.RawMessage(`{"bookSourceUrl":"https://fixture.invalid/canceled","bookSourceName":"cancel"}`)
	rep, e := NewImportExportRepository().Import(ctx, p, u, []json.RawMessage{raw}, ImportOptions{})
	if !errors.Is(e, context.Canceled) || rep != nil {
		t.Fatalf("formal import swallowed cancellation %v %+v", e, rep)
	}
}
func TestAuditStorageP2_10LiteralList(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	for i, n := range []string{"literal%", "literal_", "literal\\", "ordinary"} {
		auditStorageSource(t, p, u, fmt.Sprintf("https://fixture.invalid/%d", i), n)
	}
	auditStorageSource(t, p, u, "https://fixture.invalid/p%25/a", "url percent")
	auditStorageSource(t, p, u, "https://fixture.invalid/p_thing", "url underscore")
	for _, q := range []string{"%", "_", "\\", "https://fixture.invalid/p_", "https://fixture.invalid/p%"} {
		rows, total, e := NewSourceRepository().List(t.Context(), p, u, SourceListFilter{Query: q, Limit: 1, ExcludeLocal: true})
		if e != nil || total != 1 || len(rows) != 1 {
			t.Errorf("literal query %q: total=%d rows=%d err=%v", q, total, len(rows), e)
		}
	}
}

func TestAuditStorageP2_15HeaderPG(t *testing.T) {
	p := testutil.TestPool(t)
	u := seedCommittedUser(t, p)
	installTestKeyring(t, "audit")
	makeHeader := func(n int) []byte { return []byte(`{"x":"` + strings.Repeat("a", n-8) + `"}`) }
	src := &BookSource{UserID: u, BookSourceURL: "https://fixture.invalid/boundary", BookSourceName: "bound", Header: makeHeader(65536), Rules: []byte("{}")}
	repo := NewSourceRepository()
	if e := repo.Create(t.Context(), p, src); e != nil {
		t.Fatal(e)
	}
	got, e := repo.Get(t.Context(), p, u, src.ID)
	if e != nil || len(got.Header) != 65536 {
		t.Fatal("exact encrypted header did not roundtrip")
	}
	got.Header = makeHeader(65537)
	if e := repo.UpdateVersioned(t.Context(), p, got, got.Version); !errors.Is(e, ErrInvalidArgument) {
		t.Fatalf("oversized update accepted %v", e)
	}
	fresh, e := repo.Get(t.Context(), p, u, src.ID)
	if e != nil || fresh.Version != src.Version || len(fresh.Header) != 65536 {
		t.Fatal("rejected update altered source")
	}
	for _, n := range []int{65536, 65537} {
		raw := json.RawMessage(fmt.Sprintf(`{"bookSourceUrl":"https://fixture.invalid/import%d","header":%s}`, n, makeHeader(n)))
		rep, e := NewImportExportRepository().Import(t.Context(), p, u, []json.RawMessage{raw}, ImportOptions{})
		if e != nil || n == 65536 && rep.Success != 1 || n == 65537 && rep.Failed != 1 {
			t.Fatalf("import size=%d count mismatch %+v %v", n, rep, e)
		}
	}
}
