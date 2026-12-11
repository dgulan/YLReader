//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/service"
)

func TestOPT03BookDetailDuringProgressSave(t *testing.T) {
	// Reuse the existing deterministic query-end harness; mutations go
	// through the ordinary progress HTTP route with no tracer on that pool.
	tr := &opt03ProgressSnapshotTrace{result: make(chan error, 1)}
	ts, pool := newTestServerWithPool(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		return nil, fmt.Errorf("local book must not fetch")
	}}, func(pool *pgxpool.Pool, d *api.Deps) {
		config := pool.Config()
		config.ConnConfig.Tracer = tr
		traced, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(traced.Close)
		d.Books = service.NewBookService(traced, nil, nil)
	})
	base := ts.URL + "/api/v1"
	_, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	status, raw := importBook(t, base, token, "opt03-book-detail.txt", nil, nil, []byte("A readable chapter for the ordinary progress test."))
	if status != http.StatusCreated {
		t.Fatalf("import %d: %s", status, raw)
	}
	created := decodeImport(t, raw)
	endpoint := base + "/books/" + created.Book.ID.String()
	read := func() api.Book {
		t.Helper()
		status, raw := doJSON(t, http.MethodGet, endpoint, token, nil)
		var book api.Book
		if err := json.Unmarshal(raw, &book); err != nil || status != http.StatusOK {
			t.Fatalf("detail %d %v: %s", status, err, raw)
		}
		if book.Id != created.Book.ID || book.Progress == nil {
			t.Fatalf("invalid detail: %+v", book)
		}
		return book
	}
	tr.mutate = func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint+"/progress", strings.NewReader(`{"chapter_index":0,"char_offset":12}`))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		resp, err := ts.Client().Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		content, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("save %d: %s", resp.StatusCode, content)
		}
		return nil
	}
	tr.armed.Store(true)
	before := read()
	select {
	case err := <-tr.result:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("did not observe the concurrent save")
	}
	if before.LastReadAt != nil || before.Progress.Version != 1 || before.Progress.CharOffset != 0 {
		t.Errorf("book detail mixed snapshots: last_read_at=%v version=%d offset=%d", before.LastReadAt, before.Progress.Version, before.Progress.CharOffset)
	}
	after := read()
	if after.LastReadAt == nil || after.Progress.Version != 2 || after.Progress.CharOffset != 12 {
		t.Fatalf("detail missed completed save: last_read_at=%v version=%d offset=%d", after.LastReadAt, after.Progress.Version, after.Progress.CharOffset)
	}
}
