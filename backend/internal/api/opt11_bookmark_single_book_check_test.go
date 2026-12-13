//go:build integration

package api_test

import (
	"context"
	"encoding/json"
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

type opt11BookmarkBookStatements struct {
	reads atomic.Int32
	locks atomic.Int32
}

func (q *opt11BookmarkBookStatements) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM books WHERE user_id = $1 AND id = $2") {
		q.reads.Add(1)
	}
	if strings.Contains(d.SQL, "FROM books WHERE user_id=$1 AND id=$2 FOR UPDATE") {
		q.locks.Add(1)
	}
	return ctx
}
func (*opt11BookmarkBookStatements) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestOPT11BookmarkUsesOneAuthoritativeBookCheck(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires private integration database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("private config")
	}
	stats := &opt11BookmarkBookStatements{}
	cfg.ConnConfig.Tracer = stats
	scoped, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal("private trace pool")
	}
	t.Cleanup(scoped.Close)
	ts, pool := newTestServerOpt(t, nil, func(d *api.Deps) { d.Bookmarks = service.NewBookmarkService(scoped, d.Log) })
	base := ts.URL + "/api/v1"
	_, name, pass := seedUser(t, pool)
	token := login(t, base, name, pass)
	_, other, otherPass := seedUser(t, pool)
	otherToken := login(t, base, other, otherPass)
	status, raw := importBook(t, base, token, "bookmark-text.txt", nil, nil, []byte("第一章 稻田\n正文甲。\n第二章 河水\n正文乙。"))
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	id := decodeImport(t, raw).Book.ID
	url := base + "/books/" + id.String() + "/bookmarks"
	for _, c := range []struct {
		name, auth, note      string
		chapter, offset, want int
	}{
		{"first_chapter", token, "章一", 0, 2, http.StatusCreated},
		{"later_chapter", token, "章二", 1, 3, http.StatusCreated},
		{"duplicate_control", token, "不可覆盖", 0, 2, http.StatusConflict},
		{"outside_owner_control", otherToken, "不可写入", 1, 5, http.StatusBadRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			oldReads, oldLocks := stats.reads.Load(), stats.locks.Load()
			status, raw := doJSON(t, http.MethodPost, url, c.auth, mustJSON(t, map[string]any{"chapter_index": c.chapter, "char_offset": c.offset, "note": c.note}))
			if status != c.want {
				t.Fatalf("bookmark %d want %d %s", status, c.want, raw)
			}
			if c.want == http.StatusCreated {
				var saved api.Bookmark
				if err := json.Unmarshal(raw, &saved); err != nil || saved.BookId != id || saved.ChapterIndex != c.chapter || saved.CharOffset != c.offset || saved.Note == nil || *saved.Note != c.note {
					t.Fatalf("invalid bookmark %s %v", raw, err)
				}
				if r, l := stats.reads.Load()-oldReads, stats.locks.Load()-oldLocks; r != 0 || l != 1 {
					t.Fatalf("OPT11_BOOKMARK_DUPLICATE_LOOKUP: unlocked reads=%d locked reads=%d want 0/1", r, l)
				}
			}
		})
	}
	status, raw = doJSON(t, http.MethodGet, url, token, nil)
	var list []api.Bookmark
	if err := json.Unmarshal(raw, &list); err != nil || status != http.StatusOK || len(list) != 2 || list[0].Note == nil || *list[0].Note != "章一" || list[1].Note == nil || *list[1].Note != "章二" {
		t.Fatalf("list after save %d %s %v", status, raw, err)
	}
}
