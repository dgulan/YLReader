//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

type opt11BeforeMappingSelect struct {
	pool       *pgxpool.Pool
	book, user uuid.UUID
	armed      atomic.Bool
	deleted    atomic.Int64
}

func (m *opt11BeforeMappingSelect) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "s.book_source_name, s.book_source_url") && strings.Contains(d.SQL, "m.created_at ASC, m.id") && m.armed.CompareAndSwap(true, false) {
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		tag, err := m.pool.Exec(bounded, `DELETE FROM books WHERE user_id=$1 AND id=$2`, m.user, m.book)
		if err != nil {
			m.deleted.Store(-1)
		} else {
			m.deleted.Store(tag.RowsAffected())
		}
	}
	return ctx
}
func (*opt11BeforeMappingSelect) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOPT11MappingListUsesOneOwnedBookSnapshot(t *testing.T) {
	const origin = "https://opt11-book-mapping.fixture.invalid"
	for _, c := range []struct {
		name          string
		remove, empty bool
	}{
		{"mapping_book_removed", true, false},
		{"empty_book_removed", true, true},
		{"mapping_book_control", false, false},
		{"empty_book_control", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dsn := os.Getenv("TEST_DATABASE_URL")
			if dsn == "" {
				t.Skip("requires private integration database")
			}
			cfg, err := pgxpool.ParseConfig(dsn)
			if err != nil {
				t.Fatal("private config")
			}
			probe := &opt11BeforeMappingSelect{}
			cfg.ConnConfig.Tracer = probe
			scoped, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal("private trace pool")
			}
			t.Cleanup(scoped.Close)
			ts, db := newTestServerOpt(t, nil, func(d *api.Deps) { d.Mapping = service.NewMappingService(scoped) })
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			source := seedSource(t, db, uid, origin, "{}")
			status, book := createBook(t, base, token, "映射书籍快照", source, origin+"/book")
			if status != http.StatusCreated {
				t.Fatalf("create %d %+v", status, book)
			}
			if c.empty {
				tag, err := db.Exec(t.Context(), `DELETE FROM book_source_mappings WHERE book_id=$1`, book.ID)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("empty mapping fixture: %v", err)
				}
			}
			probe.pool, probe.book, probe.user = db, book.ID, uid
			probe.armed.Store(c.remove)
			url := base + "/books/" + book.ID.String() + "/mappings"
			status, raw := doJSON(t, http.MethodGet, url, token, nil)
			if c.remove {
				if deleted := probe.deleted.Load(); deleted != 1 {
					t.Fatalf("fixture did not remove exactly one synthetic book: %d", deleted)
				}
				if status != http.StatusNotFound || !bytes.Contains(raw, []byte(`"not_found"`)) {
					t.Fatalf("OPT11_MAPPED_BOOK_MISSING: %d %s", status, raw)
				}
				return
			}
			var items []api.BookSourceMapping
			if err := json.Unmarshal(raw, &items); err != nil || status != http.StatusOK || items == nil {
				t.Fatalf("mapping control %d %s %v", status, raw, err)
			}
			if c.empty {
				if len(items) != 0 {
					t.Fatalf("empty list %s", raw)
				}
			} else if len(items) != 1 || items[0].BookId != book.ID || items[0].SourceId != source || items[0].BookUrl != origin+"/book" {
				t.Fatalf("mapped list %s", raw)
			}
		})
	}
}
