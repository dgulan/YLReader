//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/textnorm"
	"yreader/backend/internal/repository"
)

func TestOPT05BookshelfConcurrentAdd(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		commitWinner, overlap bool
	}{
		{"winner_commits", true, true},
		{"winner_rolls_back", false, true},
		{"existing_book", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, pool := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			uid, username, password := seedUser(t, pool)
			token := login(t, base, username, password)
			active := seedSource(t, pool, uid, "https://first.fixture.invalid", "{}")
			incoming := seedSource(t, pool, uid, "https://second.fixture.invalid", "{}")
			const title, author = "共同阅读", "作者甲"
			const original, alternate = "https://first.fixture.invalid/book", "https://second.fixture.invalid/book"
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			b := &repository.Book{UserID: uid, Name: title, Author: author, NormalizedName: textnorm.NormalizeBook(title), NormalizedAuthor: textnorm.NormalizeAuthor(author), ActiveSourceID: &active}
			url := original
			b.ActiveBookURL = &url
			if err := repository.NewBookRepository().Create(ctx, tx, b); err != nil {
				t.Fatal(err)
			}
			err = repository.NewMappingRepository().Upsert(ctx, tx, uid, &repository.BookSourceMapping{BookID: b.ID, SourceID: active, BookURL: original, SyncStatus: repository.MappingStatusActive})
			if err != nil {
				t.Fatal(err)
			}
			var pid int32
			if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
				t.Fatal(err)
			}
			if !tc.overlap {
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
			}

			body := mustJSON(t, map[string]any{"name": title, "author": author, "source_id": incoming, "book_url": alternate})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/books", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			type reply struct {
				code int
				raw  []byte
				err  error
			}
			done := make(chan reply, 1)
			go func() {
				resp, err := ts.Client().Do(req)
				if err != nil {
					done <- reply{err: err}
					return
				}
				defer resp.Body.Close()
				raw, err := io.ReadAll(resp.Body)
				done <- reply{resp.StatusCode, raw, err}
			}()
			if tc.overlap {
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				for {
					var blocked bool
					err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND query LIKE '%INSERT INTO books (%' AND $1 = ANY(pg_blocking_pids(pid)))`, pid).Scan(&blocked)
					if err != nil {
						t.Fatalf("prove overlapping insert: %v", err)
					}
					if blocked {
						break
					}
					select {
					case <-tick.C:
					case r := <-done:
						t.Fatalf("add completed before observing write contention: %d %s %v", r.code, r.raw, r.err)
					case <-ctx.Done():
						t.Fatalf("missing intended write overlap: %v", ctx.Err())
					}
				}
				if tc.commitWinner {
					err = tx.Commit(ctx)
				} else {
					err = tx.Rollback(ctx)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			r := <-done
			wantStatus, wantMappings, wantActive := http.StatusCreated, 1, incoming
			if tc.commitWinner {
				wantStatus, wantMappings, wantActive = http.StatusOK, 2, active
			}
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.code != wantStatus {
				t.Fatalf("BOOKSHELF_CONCURRENT_ADD: HTTP=%d want=%d body=%s", r.code, wantStatus, r.raw)
			}
			var book api.Book
			if err := json.Unmarshal(r.raw, &book); err != nil {
				t.Fatal(err)
			}
			if book.Id == uuid.Nil || (tc.commitWinner && book.Id != b.ID) || book.ActiveSourceId == nil || *book.ActiveSourceId != wantActive {
				t.Fatalf("wrong book or active source: %s", r.raw)
			}
			if n := dbInt(t, pool, "SELECT count(*) FROM books WHERE user_id=$1 AND normalized_name=$2 AND normalized_author=$3", uid, b.NormalizedName, b.NormalizedAuthor); n != 1 {
				t.Fatalf("logical books=%d", n)
			}
			if n := dbInt(t, pool, "SELECT count(*) FROM book_source_mappings WHERE book_id=$1", book.Id); n != wantMappings {
				t.Fatalf("source mappings=%d want=%d", n, wantMappings)
			}
			wantMapping := repository.MappingStatusActive
			if tc.commitWinner {
				wantMapping = repository.MappingStatusPending
			}
			if got := dbString(t, pool, "SELECT sync_status::text FROM book_source_mappings WHERE book_id=$1 AND source_id=$2 AND book_url=$3", book.Id, incoming, alternate); got != string(wantMapping) {
				t.Fatalf("incoming mapping=%q want=%q", got, wantMapping)
			}
		})
	}
}
