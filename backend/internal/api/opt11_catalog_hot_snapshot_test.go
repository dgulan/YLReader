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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/service"
)

type opt11TOCStatements struct{ snapshots, publicationCounts atomic.Int32 }

func (q *opt11TOCStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "SELECT count(*) FROM chapters c") {
		q.publicationCounts.Add(1)
	}
	if strings.Contains(d.SQL, "SELECT stamp.last_synced_at, toc.*") {
		q.snapshots.Add(1)
	}
	return ctx
}
func (*opt11TOCStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOPT11ExistingCatalogUsesOneSnapshotQuery(t *testing.T) {
	const origin = "https://opt11-toc-query.fixture.invalid"
	const cat = origin + "/toc"
	for _, c := range []struct {
		name            string
		local, cold     bool
		wantRows, total int32
	}{
		{"online_warm", false, false, 3, 2},
		{"local_warm", true, false, 2, 2},
		{"online_first_read_control", false, true, 3, 2},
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
			tracer := &opt11TOCStatements{}
			cfg.ConnConfig.Tracer = tracer
			scoped, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal("private trace pool")
			}
			t.Cleanup(scoped.Close)
			mock := newTOCMock(map[string]string{cat: tocPage(true, []string{"/one", "/two"}, "")})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) { d.TOC = service.NewTOCService(scoped, mock, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			var book uuid.UUID
			if c.local {
				status, raw := importBook(t, base, token, "snapshot.txt", nil, nil, []byte("第一章 清晨\n甲。\n第二章 夕照\n乙。"))
				if status != http.StatusCreated {
					t.Fatalf("import %d %s", status, raw)
				}
				book = decodeImport(t, raw).Book.ID
			} else {
				src := seedSource(t, db, uid, origin, contentRulesJSON("ul.list li", "a@text", "a@href", "span.flag@text", "", "body@text", ""))
				status, b := createBook(t, base, token, "目录单次快照", src, cat)
				if status != http.StatusCreated {
					t.Fatalf("create %d %+v", status, b)
				}
				book = b.ID
			}
			url := base + "/books/" + book.String() + "/chapters"
			var expected []byte
			if !c.local && !c.cold {
				code, data := doJSON(t, http.MethodGet, url, token, nil)
				if code != http.StatusOK {
					t.Fatalf("warm fixture %d %s", code, data)
				}
				expected = append([]byte(nil), data...)
			}
			beforeSnapshots, beforeCounts, beforeFetch := tracer.snapshots.Load(), tracer.publicationCounts.Load(), mock.Count()
			status, raw := doJSON(t, http.MethodGet, url, token, nil)
			var tc api.ChapterList
			if err := json.Unmarshal(raw, &tc); err != nil || status != http.StatusOK || len(tc.Items) != int(c.wantRows) || tc.Total != int(c.total) {
				t.Fatalf("TOC %d %v %s", status, err, raw)
			}
			if expected != nil && !bytes.Equal(expected, raw) {
				t.Fatalf("warm snapshot changed %q %q", expected, raw)
			}
			wantSnapshots, wantFetch := int32(1), 0
			// The first read checks the snapshot before and after publication; publication
			// no longer recounts the rows it successfully inserted.
			if c.cold {
				wantSnapshots, wantFetch = 2, 1
			}
			if mock.Count()-beforeFetch != wantFetch {
				t.Fatalf("refetch %d expected %d", mock.Count()-beforeFetch, wantFetch)
			}
			snapshots, counts := tracer.snapshots.Load()-beforeSnapshots, tracer.publicationCounts.Load()-beforeCounts
			t.Logf("OPT11_CATALOG_WINDOW snapshots=%d publication_count=%d refetch=%d", snapshots, counts, mock.Count()-beforeFetch)
			if snapshots != wantSnapshots || counts != 0 {
				t.Fatalf("R2_OPT11_CATALOG_WINDOW: snapshots=%d want=%d publication_count=%d want=0", snapshots, wantSnapshots, counts)
			}
		})
	}
}
