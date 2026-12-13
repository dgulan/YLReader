//go:build integration

package api_test

import (
	"context"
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

type opt10NavigationQueries struct{ count atomic.Int32 }

func (q *opt10NavigationQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "c.chapter_index < $4") || strings.Contains(d.SQL, "cur.url = $") {
		q.count.Add(1)
	}
	return ctx
}
func (*opt10NavigationQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOPT10HotPaginationRechecksCatalogInOneNavigationQuery(t *testing.T) {
	const host = "https://opt10-navigation-warm.fixture.invalid"
	const toc = host + "/catalog"
	const first = host + "/chapter/01.html"
	const continuation = host + "/chapter/01-2.html"
	const other = host + "/chapter/02.html"
	for _, c := range []struct {
		name          string
		multi, change bool
	}{
		{"paginated_hit", true, false},
		{"single_page_hit", false, false},
		{"changed_catalog_refills", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			trace := &opt10NavigationQueries{}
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
			nav := ""
			if c.multi {
				nav = "<a rel='next' href='01-2.html'>下一页</a>"
			}
			dir := func(next string) string { return tocPage(true, []string{first, next}, "") }
			mock := newTOCMock(map[string]string{toc: dir(other), first: "<p id='content'>正文前段。</p>" + nav, continuation: "<p id='content'>正文次段。</p>"})
			ts, db := newTestServerOpt(t, mock, func(d *api.Deps) {
				d.Content = service.NewContentService(private, mock, sandbox.New(sandbox.Config{ScriptTimeout: 400 * time.Millisecond}, nil), testCache(), d.Storage, d.Log)
			})
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			src := seedSource(t, db, uid, host, contentRulesJSON("ul.list li", "a@text", "a@href", "span.flag@text", "", "#content@text", ""))
			var book uuid.UUID
			seedBookWithTOC(t, base, token, &book, src, toc, "目录热读核查")
			read := func() (int, chapterContentResp) { return getContent(t, base, token, book.String(), "?chapter_index=0") }
			body := "正文前段。"
			if c.multi {
				body += "\n正文次段。"
			}
			if s, r := read(); s != 200 || r.Cached || r.Content != body {
				t.Fatalf("cold %d %+v", s, r)
			}
			if c.change {
				mock.Set(toc, dir(continuation))
				if code, list := getChapters(t, base, token, book.String(), "?refresh=true"); code != 200 || list.Total != 2 {
					t.Fatalf("refresh %d %+v", code, list)
				}
				n := mock.Count()
				if s, r := read(); s != 200 || r.Cached || r.Content != "正文前段。" || mock.Count()-n != 1 {
					t.Fatalf("changed boundary lost protection %d %+v calls=%v", s, r, mock.Calls()[n:])
				}
				body = "正文前段。"
			}
			n := mock.Count()
			old := trace.count.Load()
			code, r := read()
			if code != 200 || !r.Cached || r.Content != body || r.PrevChapterIndex != nil || r.NextChapterIndex == nil || *r.NextChapterIndex != 1 || r.SourceID == nil || *r.SourceID != src || mock.Count() != n {
				t.Fatalf("hot response changed %d %+v", code, r)
			}
			if queries := trace.count.Load() - old; queries != 1 {
				t.Fatalf("OPT10_DUPLICATE_HOT_NAV_QUERY: got %d independent navigation statements, want 1", queries)
			}
		})
	}
}
