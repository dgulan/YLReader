//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

type cRuntimeFetcher struct {
	jobStarted chan struct{}
	jobStopped chan struct{}
}

func (f *cRuntimeFetcher) Get(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	reply := func(body []byte) (*fetcher.Response, error) {
		return &fetcher.Response{StatusCode: 200, Body: body, FinalURL: target}, nil
	}
	switch target {
	case "https://cf0074.fixture.invalid/large":
		b := []byte(`[{"bookSourceUrl":"https://imported.fixture.invalid","bookSourceName":"R2 Import"}]`)
		return reply(append(b, bytes.Repeat([]byte(" "), (17<<20)-len(b))...))
	case "https://cf0074.fixture.invalid/oversize":
		return nil, fetcher.ErrSourceImportTooLarge
	case "https://cf0074.fixture.invalid/records":
		return reply([]byte("[" + strings.Repeat(`{"bookSourceUrl":"https://ignored.fixture.invalid","bookSourceName":"Ignored"},`, 5000) + `{"bookSourceUrl":"https://ignored2.fixture.invalid","bookSourceName":"Ignored"}]`))
	case "https://jobs.fixture.invalid/chapter":
		return reply([]byte("<html><body>R2 synthetic chapter</body></html>"))
	case "https://jobs.fixture.invalid/block":
		select {
		case f.jobStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		select {
		case f.jobStopped <- struct{}{}:
		default:
		}
		return nil, ctx.Err()
	default:
		return nil, fetcher.ErrUpstreamError
	}
}

func newCRuntimeJobs(pool *pgxpool.Pool, f *cRuntimeFetcher, files storage.Provider) *service.JobService {
	content := service.NewContentService(pool, f, nil, cache.NewMemory(), files, nil)
	workers := service.NewWorkerPool(pool, 1, nil)
	jobs := service.NewJobService(pool, content, workers, nil)
	workers.SetExecuteFunc(jobs.ExecuteJob)
	return jobs
}

type cRuntimeExpect func(int, string, string, string, *http.Cookie, string, string) (*http.Response, []byte)

func runCRuntimeImport(t *testing.T, expect cRuntimeExpect, origin string, owner, other *http.Cookie, pool *pgxpool.Pool, uid uuid.UUID) {
	count := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM book_sources WHERE user_id=$1 AND book_source_url='https://imported.fixture.invalid'", uid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const suffix = `{"url":"https://cf0074.fixture.invalid/large"`
	_, b := expect(200, "POST", "sources/import-url", suffix+`,"dry_run":true}`, owner, origin, "1")
	if count() != 0 {
		t.Fatal("dry run wrote to the actual PostgreSQL")
	}
	_, b = expect(200, "POST", "sources/import-url", suffix+"}", owner, origin, "1")
	if !bytes.Contains(b, []byte(`"imported":1`)) || count() != 1 {
		t.Fatalf("one expected imported row: %s", b)
	}
	expect(200, "POST", "sources/import-url", suffix+"}", owner, origin, "1")
	if count() != 1 {
		t.Fatal("duplicate changed actual row count")
	}
	expect(413, "POST", "sources/import-url", `{"url":"https://cf0074.fixture.invalid/oversize"}`, owner, origin, "1")
	expect(422, "POST", "sources/import-url", `{"url":"https://cf0074.fixture.invalid/records"}`, owner, origin, "1")
	if count() != 1 {
		t.Fatal("rejected import changed the owned source rows")
	}
	_, b = expect(200, "GET", "sources/export", "", other, "", "")
	if bytes.Contains(b, []byte("R2 Import")) {
		t.Fatal("other account could export the imported source")
	}
	t.Log("R2 actual v2 HTTPS API/PG: synthetic remote payload 17 MiB, dry-run zero writes, one stored row, duplicate stable, over budget 413, >5000 records 422, owner isolation")
}

func runCRuntimeJob(t *testing.T, expect cRuntimeExpect, origin string, owner, other *http.Cookie, app *pgxpool.Pool, uid uuid.UUID, f *cRuntimeFetcher, jobs *service.JobService, files storage.Provider) {
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	jobs.StartWorkers(ctx)
	defer func() {
		q, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		jobs.StopWorkers(q)
	}()
	must := func(q string, args ...any) {
		t.Helper()
		if _, e := app.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	var src uuid.UUID
	if err := app.QueryRow(ctx, `INSERT INTO book_sources(user_id,book_source_url,book_source_name,rules) VALUES($1,'https://jobs.fixture.invalid','R2 Job','{"content":{"content":"body@text"}}') RETURNING id`, uid).Scan(&src); err != nil {
		t.Fatal(err)
	}
	start := func(name, suffix string) uuid.UUID {
		t.Helper()
		var book uuid.UUID
		if err := app.QueryRow(ctx, `INSERT INTO books(user_id,name,normalized_name,active_source_id,active_book_url,total_chapters) VALUES($1,$2,$2,$3,'https://jobs.fixture.invalid/book',1) RETURNING id`, uid, name, src).Scan(&book); err != nil {
			t.Fatal(err)
		}
		must(`INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'Chapter','chapter',$3,'r2-fixture-hash')`, book, src, "https://jobs.fixture.invalid/"+suffix)
		_, b := expect(202, "POST", "books/"+book.String()+"/cache", "{}", owner, origin, "1")
		var j struct {
			ID uuid.UUID `json:"id"`
		}
		if err := json.Unmarshal(b, &j); err != nil || j.ID == uuid.Nil {
			t.Fatal("missing DB job id")
		}
		expect(404, "GET", "jobs/"+j.ID.String(), "", other, "", "")
		return j.ID
	}
	check := func(id uuid.UUID, want string) {
		t.Helper()
		deadline := time.Now().Add(7 * time.Second)
		for time.Now().Before(deadline) {
			_, b := expect(200, "GET", "jobs/"+id.String(), "", owner, "", "")
			var j struct {
				Status    string
				Progress  int
				ErrorCode *string `json:"error_code"`
			}
			if err := json.Unmarshal(b, &j); err != nil {
				t.Fatal(err)
			}
			if j.Status == want {
				if want == "succeeded" && j.Progress != 100 {
					t.Fatal("completed job did not reach progress 100")
				}
				return
			}
			if j.Status == "failed" || j.Status == "canceled" || j.Status == "succeeded" {
				t.Fatalf("unexpected terminal job: %s %v", j.Status, j.ErrorCode)
			}
			time.Sleep(30 * time.Millisecond)
		}
		t.Fatalf("job failed to reach %s", want)
	}
	done := start("R2 complete", "chapter")
	check(done, "succeeded")
	id := start("R2 cancel", "block")
	select {
	case <-f.jobStarted:
	case <-ctx.Done():
		t.Fatal("JobPool did not reach synchronized fetch")
	}
	expect(204, "DELETE", "jobs/"+id.String(), "", owner, origin, "1")
	select {
	case <-f.jobStopped:
	case <-ctx.Done():
		t.Fatal("actual job cancel did not reach the fetch boundary")
	}
	check(id, "canceled")
	expect(409, "DELETE", "jobs/"+id.String(), "", owner, origin, "1")
	var n int
	if err := app.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE user_id=$1 AND id IN ($2,$3) AND status IN ('succeeded','canceled')", uid, done, id).Scan(&n); err != nil || n != 2 {
		t.Fatal("terminal tasks not persisted exactly once")
	}
	repo := repository.NewJobRepository()
	if j, e := repo.ClaimNext(ctx, app, "r2-fixture-after-terminal", []string{"full_cache"}); j != nil || (e != nil && e != repository.ErrNotFound) {
		t.Fatal("terminal job reclaimed")
	}
	t.Log("R2 actual v2 HTTPS API, PostgreSQL JobPool completion, owner isolation, synchronized in-flight cancel, no terminal re-claim (synthetic fetch seam)")
	// Queue with the live pool stopped, then give the job a durable claim
	// from a worker which will never execute. A new pool must not infer that
	// repeating work is safe, even if the original worker's claim is old.
	jobs.StopWorkers(ctx)
	orphan := start("R2 orphan after claim", "chapter")
	claimed, e := repo.ClaimNext(ctx, app, "r2-absent-fixture", []string{"full_cache"})
	if e != nil || claimed.ID != orphan {
		t.Fatal("fixture did not acquire the specific durable claim")
	}
	must("UPDATE jobs SET started_at=now()-interval '3 hours' WHERE id=$1", orphan)
	restart := newCRuntimeJobs(app, f, files)
	restart.StartWorkers(ctx)
	defer func() {
		q, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		restart.StopWorkers(q)
	}()
	nrun, _, e := repo.Observe(ctx, app)
	if e != nil || nrun != 1 {
		t.Fatal("orphaned job not classified as observed and unconfirmed")
	}
	check(orphan, "running")
	expect(204, "DELETE", "jobs/"+orphan.String(), "", owner, origin, "1")
	check(orphan, "canceled")
	if j, e := repo.ClaimNext(ctx, app, "r2-fixture-after-cancel", []string{"full_cache"}); j != nil || e != repository.ErrNotFound {
		t.Fatal("could reclaim the canceled orphan")
	}
	t.Log("R2 actual PG: orphan claim after alternate JobPool startup was not automatically replayed; authenticated manual cancellation made it terminal (not OS-crash recovery)")

}
