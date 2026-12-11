//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func TestResumeProgressCommittedPrecision(t *testing.T) {
	ts, pool := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
		t.Fatal("ordinary progress should not fetch a source")
		return nil, nil
	}})
	base := ts.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	token := login(t, base, name, password)
	src := seedSource(t, pool, user, "https://progress.example", "{}")
	code, book := createBook(t, base, token, "进度回读", src, "https://progress.example/book/1")
	if code != http.StatusCreated {
		t.Fatalf("create book = %d", code)
	}
	path := base + "/books/" + book.ID.String() + "/progress"
	for _, c := range []struct {
		name            string
		version, offset int
		ratio           float64
	}{{"ordinary-insert", 1, 7, .5}, {"rounded-update", 2, 12, .1234567}, {"rounded-overwrite", 3, 18, .4567891}} {
		t.Run(c.name, func(t *testing.T) {
			status, raw := doJSONH(t, http.MethodPut, path, token, mustJSON(t, map[string]any{
				"chapter_index": 0, "char_offset": c.offset, "chapter_ratio": c.ratio,
				"client_updated_at": "2026-01-02T03:04:05.123456Z",
			}), map[string]string{"If-Match": fmt.Sprintf("%q", fmt.Sprint(c.version))})
			if status != http.StatusOK {
				t.Fatalf("PUT code=%d: %s", status, raw)
			}
			var put, get api.Progress
			if err := json.Unmarshal(raw, &put); err != nil {
				t.Fatal(err)
			}
			if status, raw = doJSON(t, http.MethodGet, path, token, nil); status != http.StatusOK {
				t.Fatalf("GET code=%d: %s", status, raw)
			}
			if err := json.Unmarshal(raw, &get); err != nil {
				t.Fatal(err)
			}
			var ratio, percent float64
			var offset, version int
			if err := pool.QueryRow(t.Context(), "SELECT chapter_ratio::float8,progress_percent::float8,char_offset,version FROM reading_progress WHERE user_id=$1 AND book_id=$2", user, book.ID).Scan(&ratio, &percent, &offset, &version); err != nil {
				t.Fatal(err)
			}
			if get.ProgressPercent == nil || *get.ProgressPercent != percent || get.ChapterRatio != ratio || version != c.version+1 || get.Version != version || put.Version != version || put.CharOffset != offset || offset != c.offset {
				t.Fatalf("committed position/version or GET mismatch with SQL: %d %d %v %v", offset, version, ratio, percent)
			}
			t.Logf("independent SQL readback: version=%d ratio=%v percent=%v", version, ratio, percent)
			if put.ProgressPercent == nil || *put.ProgressPercent != percent || put.ChapterRatio != ratio {
				t.Errorf("successful PUT returned non-persisted numbers: got %v/%v, SQL %.8f/%.8f", put.ChapterRatio, put.ProgressPercent, ratio, percent)
			}
		})
	}
}
