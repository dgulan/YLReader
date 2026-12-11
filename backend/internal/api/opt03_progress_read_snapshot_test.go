//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/service"
)

type opt03ProgressSnapshotKey struct{}
type opt03ProgressSnapshotTrace struct {
	armed  atomic.Bool
	mutate func(context.Context) error
	result chan error
}

func (tr *opt03ProgressSnapshotTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(strings.ToLower(data.SQL), "from books ") && tr.armed.CompareAndSwap(true, false) {
		return context.WithValue(ctx, opt03ProgressSnapshotKey{}, true)
	}
	return ctx
}
func (tr *opt03ProgressSnapshotTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(opt03ProgressSnapshotKey{}) == true {
		tr.result <- tr.mutate(ctx)
	}
}

func TestOPT03ProgressReadDuringBookRemoval(t *testing.T) {
	tr := &opt03ProgressSnapshotTrace{result: make(chan error, 1)}
	ts, pool := newTestServerWithPool(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("local book progress must not access a source")
		return nil, nil
	}}, func(pool *pgxpool.Pool, d *api.Deps) {
		config := pool.Config()
		config.ConnConfig.Tracer = tr
		traced, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		d.Progress = service.NewProgressService(traced)
	})
	base := ts.URL + "/api/v1"
	uid, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	status, raw := importBook(t, base, token, "opt03-removal.txt", nil, nil, []byte("Offline reading fixture."))
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	book := decodeImport(t, raw)
	url := base + "/books/" + book.Book.ID.String() + "/progress"
	get := func() (int, api.Progress) {
		t.Helper()
		status, raw := doJSON(t, http.MethodGet, url, token, nil)
		var progress api.Progress
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &progress); err != nil {
				t.Fatal(err)
			}
		}
		return status, progress
	}
	if status, p := get(); status != http.StatusOK || p.Version != 1 || p.CharOffset != 0 {
		t.Fatalf("new book status=%d progress=%+v", status, p)
	}
	status, raw = doJSONH(t, http.MethodPut, url, token, []byte(`{"chapter_index":0,"char_offset":7}`), map[string]string{"If-Match": "\"1\""})
	if status != http.StatusOK {
		t.Fatalf("save %d: %s", status, raw)
	}
	tr.mutate = func(ctx context.Context) error {
		_, err := pool.Exec(ctx, "DELETE FROM books WHERE user_id=$1 AND id=$2", uid, book.Book.ID)
		return err
	}
	tr.armed.Store(true)
	status, progress := get()
	select {
	case err := <-tr.result:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("did not intercept a completed database read")
	}
	var remaining int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM reading_progress WHERE user_id=$1 AND book_id=$2", uid, book.Book.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("independent read remaining=%d err=%v", remaining, err)
	}
	if status != http.StatusOK || progress.CharOffset != 7 || progress.Version != 2 {
		t.Fatalf("synthesized phantom progress after delete: status=%d version=%d offset=%d", status, progress.Version, progress.CharOffset)
	}
	if status, _ := get(); status != http.StatusNotFound {
		t.Fatalf("later read status=%d, want 404", status)
	}
}
