//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

type opt11ProgressBookReads struct{ n atomic.Int32 }

func (q *opt11ProgressBookReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM books WHERE user_id = $1 AND id = $2") || strings.Contains(d.SQL, "FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE") {
		q.n.Add(1)
	}
	return ctx
}
func (*opt11ProgressBookReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestOPT11ProgressUsesLockedChapterCount(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires private integration database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("private config")
	}
	q := &opt11ProgressBookReads{}
	cfg.ConnConfig.Tracer = q
	scoped, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal("private trace pool")
	}
	t.Cleanup(scoped.Close)
	ts, pool := newTestServerOpt(t, nil, func(d *api.Deps) { d.Progress = service.NewProgressService(scoped) })
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	status, raw := importBook(t, base, token, "progress-query.txt", nil, nil, []byte("第一章 初见\n正文甲。\n第二章 转场\n正文乙。"))
	if status != http.StatusCreated {
		t.Fatalf("import %d %s", status, raw)
	}
	imported := decodeImport(t, raw)
	url := base + "/books/" + imported.Book.ID.String()
	payload := mustJSON(t, map[string]any{"chapter_index": 1, "char_offset": 2, "chapter_title": "转场", "chapter_ratio": 0.5})
	for _, c := range []struct {
		name          string
		version, want int
	}{
		{"first_save", 1, http.StatusOK},
		{"second_save", 2, http.StatusOK},
		{"stale_conflict_control", 1, http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := q.n.Load()
			status, raw := doJSONH(t, http.MethodPut, url+"/progress", token, payload, map[string]string{"If-Match": fmt.Sprintf("\"%d\"", c.version)})
			if status != c.want {
				t.Fatalf("save %d want %d %s", status, c.want, raw)
			}
			if status == http.StatusOK {
				var p api.Progress
				if err := json.Unmarshal(raw, &p); err != nil || p.Version != c.version+1 || p.ChapterIndex != 1 || p.CharOffset != 2 || p.ProgressPercent == nil || *p.ProgressPercent != 75 {
					t.Fatalf("save projection %s %v", raw, err)
				}
				if n := q.n.Load() - before; n != 1 {
					t.Fatalf("OPT11_PROGRESS_CHAPTER_COUNT: got %d book queries want 1", n)
				}
			}
		})
	}
	status, raw = doJSON(t, http.MethodGet, url, token, nil)
	var book api.Book
	if err := json.Unmarshal(raw, &book); err != nil || status != http.StatusOK || book.LastReadAt == nil || book.Progress == nil || book.Progress.Version != 3 || book.Progress.CharOffset != 2 {
		t.Fatalf("latest shelf/detail after conflict %d %s %v", status, raw, err)
	}
}
