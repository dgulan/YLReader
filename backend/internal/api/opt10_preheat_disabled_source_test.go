//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/service"
)

func TestOPT10QueuedPreheatHonorsDisabledSource(t *testing.T) {
	for _, tc := range []struct {
		name           string
		disable, other bool
	}{
		{"active_disabled_after_queue", true, false},
		{"other_disabled_after_queue", true, true},
		{"active_enabled_control", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &msFetcher{}
			var jobs *service.JobService
			ts, pool := newTestServerWithPool(t, f, func(_ *pgxpool.Pool, deps *api.Deps) { jobs = deps.Jobs })
			base := ts.URL + "/api/v1"
			uid, name, pass := seedUser(t, pool)
			token := login(t, base, name, pass)
			mb := seedMultiSourceBook(t, pool, base, token, uid, "排队预热书", 2, 2)
			target := mb.ActiveSource
			if tc.other {
				target = mb.OtherSource
			}
			status, raw := cacheJob(t, base, token, mb.BookID, map[string]any{"source_id": target})
			var job struct {
				ID uuid.UUID `json:"id"`
			}
			if err := json.Unmarshal(raw, &job); err != nil || status != http.StatusAccepted || job.ID == uuid.Nil {
				t.Fatalf("queue %d %v %s", status, err, raw)
			}
			if tc.disable {
				url := base + "/sources/" + target.String()
				status, raw = doJSON(t, http.MethodGet, url, token, nil)
				var source api.Source
				if err := json.Unmarshal(raw, &source); err != nil || status != http.StatusOK {
					t.Fatalf("get source %d %v %s", status, err, raw)
				}
				status, raw = doJSON(t, http.MethodPut, url, token, mustJSON(t, map[string]any{"version": source.Version, "enabled": false}))
				if status != http.StatusOK {
					t.Fatalf("disable %d %s", status, raw)
				}
				if n := dbInt(t, pool, `SELECT count(*) FROM book_sources WHERE id=$1 AND enabled=false`, target); n != 1 {
					t.Fatalf("source not disabled: %s", raw)
				}
			}
			count := f.count()
			jobs.StartWorkers(context.Background())
			defer jobs.StopWorkers(context.Background())
			jobs.Notify()
			got, _ := waitJobDone(t, pool, job.ID)
			delta := f.count() - count
			if tc.disable {
				if got != "failed" || delta != 0 {
					t.Fatalf("OPT10_QUEUED_DISABLED: state=%s calls=%d want failed/0", got, delta)
				}
				if code := dbString(t, pool, `SELECT coalesce(error_code,'') FROM jobs WHERE id=$1`, job.ID); code != "content_unavailable" {
					t.Fatalf("wrong reason: %q", code)
				}
			} else if got != "succeeded" || delta != 2 {
				t.Fatalf("enabled control state=%s calls=%d", got, delta)
			}
			if active := dbString(t, pool, `SELECT active_source_id::text FROM books WHERE id=$1`, mb.BookID); active != mb.ActiveSource.String() {
				t.Fatal("book source moved")
			}
		})
	}
}
