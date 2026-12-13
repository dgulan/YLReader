//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"sync/atomic"
	"testing"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
)

func TestOPT09ShelfMergeDoesNotRefetchAnExistingCover(t *testing.T) {
	const a = "https://existing-opt09.fixture.invalid"
	const b = "https://alternate-opt09.fixture.invalid"
	for _, c := range []struct {
		name, seedCover, expected string
		haveBook, wantFetch       bool
	}{
		{"covered_existing_book", a + "/original.jpg", a + "/original.jpg", true, false},
		{"existing_book_without_cover", "", b + "/new.jpg", true, true},
		{"new_book_fetches_cover", "", b + "/new.jpg", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var calls atomic.Int32
			ft := mockFetcher{fn: func(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
				if target == a+"/book" {
					return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<p>No cover</p>")}, nil
				}
				if target != b+"/book" {
					return nil, fmt.Errorf("unexpected synthetic target %q", target)
				}
				calls.Add(1)
				return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<meta property='og:image' content='/new.jpg'>")}, nil
			}}
			ts, db := newTestServerOpt(t, ft, func(d *api.Deps) { d.Books.WithFetcher(ft, sandbox.New(sandbox.Config{}, nil)) })
			base := ts.URL + "/api/v1"
			uid, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			srcA := seedSource(t, db, uid, a, "{}")
			srcB := seedSource(t, db, uid, b, "{}")
			add := func(src uuid.UUID, url, cover string) (int, api.Book) {
				t.Helper()
				data := map[string]any{"source_id": src, "book_url": url, "name": "既有书封", "author": "合成作者"}
				if cover != "" {
					data["cover_url"] = cover
				}
				code, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, data))
				var book api.Book
				if err := json.Unmarshal(raw, &book); err != nil || book.Id == uuid.Nil {
					t.Fatalf("add %d %s %v", code, raw, err)
				}
				return code, book
			}
			var before api.Book
			if c.haveBook {
				code, book := add(srcA, a+"/book", c.seedCover)
				if code != 201 {
					t.Fatalf("seed code %d", code)
				}
				before = book
			}
			n := calls.Load()
			code, after := add(srcB, b+"/book", "")
			if c.haveBook && (code != 200 || before.Id != after.Id || after.ActiveSourceId == nil || *after.ActiveSourceId != srcA) {
				t.Fatalf("merge changed active identity %d %+v", code, after)
			}
			if !c.haveBook && (code != 201 || after.ActiveSourceId == nil || *after.ActiveSourceId != srcB) {
				t.Fatalf("new book identity %d %+v", code, after)
			}
			var sqlCover *string
			if err := db.QueryRow(t.Context(), "select cover_url from books where id=$1 and user_id=$2", after.Id, uid).Scan(&sqlCover); err != nil {
				t.Fatal(err)
			}
			if opt06Text(after.CoverUrl) != c.expected || opt06Text(sqlCover) != c.expected {
				t.Fatalf("cover response %q DB %q want %q", opt06Text(after.CoverUrl), opt06Text(sqlCover), c.expected)
			}
			var mapping int
			if err := db.QueryRow(t.Context(), "select count(*) from book_source_mappings where book_id=$1 and source_id=$2", after.Id, srcB).Scan(&mapping); err != nil || mapping != 1 {
				t.Fatalf("mapping not merged %d %v", mapping, err)
			}
			var want int32
			if c.wantFetch {
				want = 1
			}
			if calls.Load()-n != want {
				t.Fatalf("OPT09_SHELF_MERGE_COVER_REFETCH: got %d new source requests want %d", calls.Load()-n, want)
			}
		})
	}
}
