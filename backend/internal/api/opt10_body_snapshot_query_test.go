//go:build integration

package api_test

import (
	"context"
	"fmt"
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
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/service"
)

type opt10ContentInputQueries struct{ count atomic.Int32 }

func (q *opt10ContentInputQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM books WHERE user_id = $1 AND id = $2") || strings.Contains(d.SQL, "FROM reading_progress WHERE user_id = $1 AND book_id = $2") {
		q.count.Add(1)
	}
	return ctx
}
func (*opt10ContentInputQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOPT10WarmBodyInputsUseOneBookProgressSnapshot(t *testing.T) {
	const host = "https://opt10-reading-snapshot.fixture.invalid"
	const target = host + "/chapter"
	for _, c := range []struct {
		name string
		save bool
	}{
		{"unread_book", false}, {"saved_position", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			trace := &opt10ContentInputQueries{}
			dsn := os.Getenv("TEST_DATABASE_URL")
			if dsn == "" {
				t.Skip("requires private integration database")
			}
			cfg, err := pgxpool.ParseConfig(dsn)
			if err != nil {
				t.Fatal("parse private test connection")
			}
			cfg.ConnConfig.Tracer = trace
			private, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal("open private trace pool")
			}
			t.Cleanup(private.Close)
			mock := newTOCMock(map[string]string{host + "/book": tocPage(false, []string{target}, ""), target: "<p id='content'>现有正文。</p>"})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) {
				d.Content = service.NewContentService(private, mock, sandbox.New(sandbox.Config{ScriptTimeout: 400 * time.Millisecond}, nil), testCache(), d.Storage, d.Log)
			})
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, host+"/book", "阅读输入快照")
			if c.save {
				code, raw := doJSONH(t, http.MethodPut, base+"/books/"+book.String()+"/progress", token, mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": 2, "chapter_ratio": .25, "chapter_title": "固定标签", "device_id": "fixture", "client_updated_at": "2026-01-01T00:00:00Z"}), map[string]string{"If-Match": fmt.Sprintf("\"%d\"", 1)})
				if code != 200 {
					t.Fatalf("save %d %s", code, raw)
				}
			}
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			if s, x := read(); s != 200 || x.Cached || x.Content != "现有正文。" {
				t.Fatalf("cold %d %+v", s, x)
			}
			n := mock.Count()
			old := trace.count.Load()
			s, x := read()
			if s != 200 || !x.Cached || x.Content != "现有正文。" || x.SourceID == nil || *x.SourceID != src || mock.Count() != n {
				t.Fatalf("warm body changed %d %+v", s, x)
			}
			var saved int
			if err := db.QueryRow(t.Context(), "select count(*) from reading_progress where user_id=$1 and book_id=$2", uid, book).Scan(&saved); err != nil || c.save != (saved == 1) {
				t.Fatalf("unexpected progress writes %d %v", saved, err)
			}
			if shots := trace.count.Load() - old; shots != 1 {
				t.Fatalf("OPT10_DUPLICATE_BODY_INPUT_QUERY: got %d book/progress query statements, want 1", shots)
			}
		})
	}
	t.Run("missing_book_control", func(t *testing.T) {
		mock := newTOCMock(nil)
		ts, db := newTestServer(t, mock)
		base := ts.URL + "/api/v1"
		_, u, p := seedUser(t, db)
		token := login(t, base, u, p)
		if code, out := getContent(t, base, token, uuid.NewString(), "?chapter_index=0"); code != http.StatusNotFound || mock.Count() != 0 {
			t.Fatalf("missing book control %d %+v", code, out)
		}
	})
}
