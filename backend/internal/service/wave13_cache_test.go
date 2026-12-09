//go:build integration

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

func TestWave13CachePreheatOwnCatalogue(t *testing.T) {
	f := relocationSeed(t, 4)
	ctx := t.Context()
	execConsistencySQL(t, f.pool, `DELETE FROM chapters WHERE book_id=$1 AND source_id=$2 AND chapter_index>=3`, f.book, f.a)
	execConsistencySQL(t, f.pool, `UPDATE chapters SET url='https://fixture.invalid/' || source_id || '/' || chapter_index WHERE book_id=$1`, f.book)
	for _, target := range []struct {
		id    uuid.UUID
		count int
	}{{f.a, 3}, {f.b, 4}} {
		var urls []string
		fetch := wave08Fetcher(func(_ context.Context, addr string) (*fetcher.Response, error) {
			urls = append(urls, addr)
			return &fetcher.Response{StatusCode: 200, FinalURL: addr, Body: []byte("<p>fixture</p>")}, nil
		})
		jobs := NewJobService(f.pool, NewContentService(f.pool, fetch, nil, cache.NewMemory(), nil, nil), nil, nil)
		job, err := jobs.CacheBook(ctx, f.user, f.book, CacheBookInput{SourceID: &target.id})
		if err != nil {
			t.Fatal(err)
		}
		// Drive the existing executor synchronously, like the Wave-11 fixture.
		execConsistencySQL(t, f.pool, `UPDATE jobs SET status='running' WHERE id=$1`, job.ID)
		if err := jobs.ExecuteJob(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
		final, err := jobs.jobs.GetByID(ctx, f.pool, f.user, job.ID)
		if err != nil || final.Status != "succeeded" || final.Result == nil {
			t.Fatalf("preheat final job: %+v %v", final, err)
		}
		var result struct {
			Total     int       `json:"total"`
			Attempted int       `json:"attempted"`
			Succeeded int       `json:"succeeded"`
			Source    uuid.UUID `json:"target_source_id"`
		}
		if err := json.Unmarshal(*final.Result, &result); err != nil {
			t.Fatal(err)
		}
		want := make([]string, target.count)
		for i := range want {
			want[i] = fmt.Sprintf("https://fixture.invalid/%s/%d", target.id, i)
		}
		if result.Source != target.id || result.Total != target.count || result.Attempted != target.count ||
			result.Succeeded != target.count || !slices.Equal(urls, want) {
			t.Fatalf("preheat target=%s result=%+v URLs=%v, want %v", target.id, result, urls, want)
		}
		wrong := slices.Clone(urls)
		wrong[0] = "https://fixture.invalid/wrong-source/0"
		if len(wrong) != target.count || slices.Equal(wrong, want) || slices.Equal(urls[:len(urls)-1], want) {
			t.Fatal("wrong-source or missing fetch escaped the new URL/count assertion")
		}
		t.Logf("target=%s total/attempted/succeeded=%d/%d/%d URLs=%v; wrong-source URL passes count-only check", target.id, result.Total, result.Attempted, result.Succeeded, urls)
	}
	if got, err := repository.NewBookRepository().Get(ctx, f.pool, f.user, f.book); err != nil || got.ActiveSourceID == nil || *got.ActiveSourceID != f.a {
		t.Fatalf("preheat changed book active source: %+v %v", got, err)
	}
}
