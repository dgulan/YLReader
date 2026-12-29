package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/repository"
)

type windowTx struct {
	pgx.Tx
	pool *windowPool
}

func (t windowTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := ctx.Err(); err != nil {
		return pgconn.CommandTag{}, err
	}
	if strings.Contains(sql, "UPDATE jobs") {
		t.pool.code, _ = args[1].(string)
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}
func (t windowTx) Commit(ctx context.Context) error {
	t.pool.committed = ctx.Err() == nil
	return ctx.Err()
}
func (windowTx) Rollback(context.Context) error { return pgx.ErrTxClosed }

type windowPool struct {
	failingProbePool
	code      string
	committed bool
}

func (p *windowPool) Begin(ctx context.Context) (pgx.Tx, error) {
	return windowTx{pool: p}, ctx.Err()
}

func TestExpiredJobWindowRecordsTerminalFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		cause      error
		determined bool
		want       string
	}{
		{"window", errJobWindowExpired, true, "job_timeout"},
		{"unconfirmed effect", errJobWindowExpired, false, ""},
		{"other deadline", context.DeadlineExceeded, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Second), tc.cause)
			defer cancel()
			pool := &windowPool{failingProbePool: failingProbePool{err: errors.New("unexpected query")}}
			id := uuid.New()
			x := &jobExecution{pool: NewWorkerPool(nil, 1, nil), job: &repository.Job{ID: id, Type: "full_cache"},
				claim: repository.JobClaim{ID: id, WorkerID: uuid.NewString(), Attempts: 1}}
			s := &JobService{pool: pool, jobs: repository.NewJobRepository()}
			err := s.stopExecution(ctx, x, tc.determined)
			if pool.code != tc.want || pool.committed != (tc.want != "") || (err == nil) != (tc.want != "") {
				t.Fatalf("code=%q committed=%v err=%v", pool.code, pool.committed, err)
			}
		})
	}
}

// 限流间隔 500ms 时，长目录的总耗时必然超过单页的 10s 上限。
func TestTOCBudgetIsPerPage(t *testing.T) {
	var budgets []time.Duration
	ft := &tocCompleteFetcher{}
	ft.page = func(ctx context.Context, target string) (*fetcher.Response, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("page fetch has no deadline")
		}
		budgets = append(budgets, time.Until(deadline))
		time.Sleep(20 * time.Millisecond)
		next := ""
		if ft.calls < 5 {
			next = "/page" + string(rune('0'+ft.calls+1))
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(tocCompletePage(string(rune('a'+ft.calls)), next))}, nil
	}
	s := &TOCService{ft: ft, sleep: func(context.Context, time.Duration) error { return nil }}
	got, err := s.fetchTOC(t.Context(), tocCompleteRules(), "https://example.com/book")
	if err != nil || len(got) != 5 {
		t.Fatal(len(got), err)
	}
	for i, left := range budgets {
		if left > tocPageBudget || left < tocPageBudget-15*time.Millisecond {
			t.Errorf("page %d started with %v, want a fresh %v", i+1, left, tocPageBudget)
		}
	}

	// 总预算仍然生效，且不返回部分目录。
	ft.calls, s.budget = 0, 30*time.Millisecond
	if got, err := s.fetchTOC(t.Context(), tocCompleteRules(), "https://example.com/book"); !errors.Is(err, context.DeadlineExceeded) || got != nil {
		t.Fatalf("total budget ignored: rows=%d err=%v", len(got), err)
	}
	if tocBudget >= JobExecutionWindow("toc_refresh") || tocJobBudget >= JobExecutionWindow("toc_refresh") {
		t.Fatal("toc budget leaves no time to store the result")
	}
}

func TestScriptRequestHeaders(t *testing.T) {
	src := &repository.BookSource{ID: uuid.New(), BookSourceURL: "https://books.example",
		Header: json.RawMessage(`{"User-Agent":"UA","Cookie":"sid=1","Referer":"https://books.example/","X-Token":"t"}`)}
	ctx := sourceFetchContext(t.Context(), src)
	const form, jsonType = "application/x-www-form-urlencoded", "application/json; charset=utf-8"
	for _, tc := range []struct {
		name, target, body, cookie, contentType string
	}{
		{"get", "https://books.example/api", "", "sid=1", ""},
		{"form", "https://books.example/api", "q=a&page=2", "sid=1", form},
		{"json", "https://books.example/api", ` {"q":"a"}`, "sid=1", jsonType},
		{"not json", "https://books.example/api", `{q}`, "sid=1", form},
		{"other origin", "https://other.example/api", "q=a", "", form},
		{"other scheme", "http://books.example/api", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ScriptRequestHeaders(ctx, tc.target, []byte(tc.body))
			if h.Get("User-Agent") != "UA" || h.Get("Cookie") != tc.cookie || h.Get("Content-Type") != tc.contentType {
				t.Fatalf("headers = %v", h)
			}
			if tc.cookie == "" && (h.Get("Referer") != "" || h.Get("X-Token") != "") {
				t.Fatalf("source credentials left their origin: %v", h)
			}
		})
	}
	if h := ScriptRequestHeaders(context.Background(), "https://books.example", nil); len(h) != 0 {
		t.Fatalf("headers without a source: %v", h)
	}
	if src := ctx.Value(scriptHeadersKey{}).(scriptHeaders); src.header.Get("Content-Type") != "" {
		t.Fatal("request headers mutated the source configuration", http.Header(src.header))
	}
}
