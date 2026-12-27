//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

// TestWave58CF0127_SwitchSourceAPI exercises the real POST /api/v1/books/{bookId}/switch-source
// HTTP endpoint on real PostgreSQL for cross-source positive control and refusal of stale same-source catalogues.
func TestWave58CF0127_SwitchSourceAPI(t *testing.T) {
	if os.Getenv("YLREADER_REQUIRE_REAL_PG") == "1" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("YLREADER_REQUIRE_REAL_PG=1 requires TEST_DATABASE_URL; refusing SKIP")
	}

	ctx := context.Background()

	t.Run("positive_control_cross_source_switch_preserves_progress_contract", func(t *testing.T) {
		s := newWave24Server(t, newTOCMock(nil), nil)
		book, _, targetURL := wave24SeedSwitch(t, s)
		beforeProgVer := dbInt(t, s.db, `SELECT version FROM reading_progress WHERE user_id=$1 AND book_id=$2`, s.user, book.BookID)

		res := s.request(ctx, http.MethodPost, wave24BookPath(book.BookID)+"/switch-source", wave24SwitchBody(t, book.OtherSource, ""))
		if res.err != nil || res.status != http.StatusOK {
			t.Fatalf("cross-source switch HTTP=%d err=%v body=%s", res.status, res.err, res.body)
		}
		wave24Active(t, s, book.BookID, book.OtherSource, targetURL, [16]byte{})

		afterProgVer := dbInt(t, s.db, `SELECT version FROM reading_progress WHERE user_id=$1 AND book_id=$2`, s.user, book.BookID)
		if afterProgVer != beforeProgVer+1 {
			t.Fatalf("reading_progress version=%d, want %d", afterProgVer, beforeProgVer+1)
		}
	})

	t.Run("same_source_new_url_without_new_catalogue_is_rejected", func(t *testing.T) {
		s := newWave24Server(t, newTOCMock(nil), nil)
		book, _, _ := wave24SeedSwitch(t, s)
		oldURL := dbString(t, s.db, `SELECT active_book_url FROM books WHERE id=$1`, book.BookID)
		oldProgVer := dbInt(t, s.db, `SELECT version FROM reading_progress WHERE user_id=$1 AND book_id=$2`, s.user, book.BookID)
		const mappingSnapshot = `SELECT COALESCE(jsonb_agg(to_jsonb(m) ORDER BY m.id)::text,'[]') FROM book_source_mappings m WHERE book_id=$1 AND sync_status='active'`
		const chapterSnapshot = `SELECT md5(COALESCE(jsonb_agg(to_jsonb(c) ORDER BY c.id)::text,'[]')) FROM chapters c WHERE book_id=$1`
		oldMapping := dbString(t, s.db, mappingSnapshot, book.BookID)
		oldChapters := dbString(t, s.db, chapterSnapshot, book.BookID)
		newURL := "https://mock-ms1.example/book-migrated-domain-v2"

		res := s.request(ctx, http.MethodPost, wave24BookPath(book.BookID)+"/switch-source", wave24SwitchBody(t, book.ActiveSource, newURL))

		// Always record post-call DB state before asserting status so rejection cleanliness is proved in raw logs.
		afterURL := dbString(t, s.db, `SELECT active_book_url FROM books WHERE id=$1`, book.BookID)
		afterProgVer := dbInt(t, s.db, `SELECT version FROM reading_progress WHERE user_id=$1 AND book_id=$2`, s.user, book.BookID)
		activeCount := dbInt(t, s.db, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND sync_status='active'`, book.BookID)
		t.Logf("same-source switch HTTP=%d body=%s db_url=%q prog_ver=%d->%d active_count=%d",
			res.status, string(res.body), afterURL, oldProgVer, afterProgVer, activeCount)

		if afterURL != oldURL || afterProgVer != oldProgVer || activeCount != 1 ||
			dbString(t, s.db, mappingSnapshot, book.BookID) != oldMapping ||
			dbString(t, s.db, chapterSnapshot, book.BookID) != oldChapters {
			t.Errorf("rollback integrity broken: url=%q(want %q) prog_ver=%d(want %d) active_count=%d", afterURL, oldURL, afterProgVer, oldProgVer, activeCount)
		}
		var payload struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		decodeErr := json.Unmarshal(res.body, &payload)
		if res.err != nil || decodeErr != nil || res.status != http.StatusUnprocessableEntity || payload.Error.Code != "relocation_failed" {
			t.Fatalf("stale catalogue reuse must be rejected: HTTP %d code=%q err=%v decode=%v", res.status, payload.Error.Code, res.err, decodeErr)
		}
		wave24Active(t, s, book.BookID, book.ActiveSource, oldURL, [16]byte{})
	})
}
