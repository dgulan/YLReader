//go:build integration

package api_test

import (
	"context"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/service"
)

func TestIntegrationR1TOCMappingQueryError(t *testing.T) {
	var hits atomic.Int32
	const origin = "https://integration-r1-mapping-error.fixture.invalid"
	ft := mockFetcher{fn: func(ctx context.Context, u string, h http.Header) (*fetcher.Response, error) {
		hits.Add(1)
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(tocPage(false, []string{"/chapter/new"}, ""))}, nil
	}}
	config, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["lock_timeout"] = "600ms"
	constrained, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer constrained.Close()
	server, pool := newTestServerOpt(t, ft, func(d *api.Deps) {
		d.TOC = service.NewTOCService(constrained, ft, sandbox.New(sandbox.Config{ScriptTimeout: 400 * time.Millisecond}, nil))
	})
	base := server.URL + "/api/v1"
	uid, user, pass := seedUser(t, pool)
	token := login(t, base, user, pass)
	src := seedSource(t, pool, uid, origin, tocRulesJSON("ul.list li", "a@text", "a@href", "", ""))
	_, book := createBook(t, base, token, "R1 TOC mapping SQL error", src, origin+"/catalog")
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(t.Context(), "LOCK TABLE book_source_mappings IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	status, body := doJSON(t, http.MethodGet, base+"/books/"+book.ID.String()+"/chapters?refresh=true", token, nil)
	t.Logf("mapping lock held; response=%d %s fetch_hits=%d", status, body, hits.Load())
	if status != 500 {
		t.Errorf("expected a real DB error, got %d", status)
	}
	if hits.Load() != 0 {
		t.Errorf("MAPPING_QUERY_ERROR_INCORRECTLY_FELL_BACK: fetch_hits=%d", hits.Load())
	}
	if err := tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM chapters WHERE book_id=$1", book.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed refresh changed chapters: %d %v", count, err)
	}
}
