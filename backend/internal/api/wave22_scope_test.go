//go:build integration

package api_test

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"yreader/backend/internal/api"
	"yreader/backend/internal/repository"
)

func wave22BookState(t *testing.T, db *pgxpool.Pool, id uuid.UUID) string {
	t.Helper()
	return dbString(t, db, "SELECT jsonb_build_array(to_jsonb(b),"+
		"(SELECT jsonb_agg(to_jsonb(m) ORDER BY m.id) FROM book_source_mappings m WHERE m.book_id=b.id),"+
		"(SELECT jsonb_agg(to_jsonb(p)) FROM reading_progress p WHERE p.book_id=b.id),"+
		"(SELECT jsonb_agg(to_jsonb(c) ORDER BY c.id) FROM chapters c WHERE c.book_id=b.id),"+
		"(SELECT jsonb_agg(to_jsonb(o) ORDER BY o.chapter_index) FROM chapter_source_overrides o WHERE o.book_id=b.id),"+
		"(SELECT jsonb_agg(to_jsonb(j) ORDER BY j.id) FROM jobs j WHERE j.user_id=b.user_id AND j.payload->>'book_id'=b.id::text))::text FROM books b WHERE id=$1", id)
}

func TestWave22CF0048MappingEligibility(t *testing.T) {
	mock := newTOCMock(nil)
	ts, db := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	user, name, pass := seedUser(t, db)
	peer, peerName, peerPass := seedUser(t, db)
	token, peerToken := login(t, base, name, pass), login(t, base, peerName, peerPass)
	book := seedMultiSourceBook(t, db, base, token, user, "Online eligibility", 2, 2)
	peerBook := seedMultiSourceBook(t, db, base, peerToken, peer, "Peer eligibility", 2, 2)
	status, raw := importBook(t, base, token, "wave22.txt", nil, nil, []byte("Synthetic local chapter body."))
	if status != 201 {
		t.Fatalf("local import HTTP %d: %s", status, raw)
	}
	local := decodeImport(t, raw).Book.ID
	virtual := uuid.MustParse(dbString(t, db, "SELECT active_source_id::text FROM books WHERE id=$1", local))
	insertChapters(t, db, book.BookID, virtual, 1, "https://fixture.invalid/virtual/%d")
	execWave14(t, db, "INSERT INTO reading_progress(user_id,book_id,chapter_index,char_offset,client_updated_at,version) VALUES($1,$2,0,11,now(),3)", user, book.BookID)
	post := func(book, src uuid.UUID, path, url string, dry bool) (int, []byte) {
		body := map[string]any{"source_id": src}
		if url != "" {
			body["book_url"] = url
		}
		if path == "switch-source" {
			body["dry_run"] = dry
		}
		return doJSON(t, http.MethodPost, base+"/books/"+book.String()+"/"+path, token, mustJSON(t, body))
	}
	for _, tc := range []struct {
		name, path, url, code string
		book, src             uuid.UUID
		status                int
	}{
		{"local_add", "mappings", "https://fixture.invalid/local", "validation_error", local, book.OtherSource, 400},
		{"virtual_add", "mappings", "https://fixture.invalid/virtual", "unprocessable_entity", book.BookID, virtual, 422},
		{"virtual_switch", "switch-source", "https://fixture.invalid/virtual", "validation_error", book.BookID, virtual, 400},
		{"blocked_address_add", "mappings", "http://127.0.0.1/fixture", "blocked_private_address", book.BookID, book.OtherSource, 403},
		{"blocked_address_switch", "switch-source", "http://127.0.0.1/fixture", "blocked_private_address", book.BookID, book.OtherSource, 403},
		{"userinfo_add", "mappings", "https://fixture@fixture.invalid/book", "validation_error", book.BookID, book.OtherSource, 400},
		{"userinfo_switch", "switch-source", "https://fixture@fixture.invalid/book", "validation_error", book.BookID, book.OtherSource, 400},
		{"local_switch", "switch-source", "https://fixture.invalid/book", "validation_error", local, book.OtherSource, 400},
		{"other_book", "mappings", "https://fixture.invalid/book", "not_found", peerBook.BookID, book.OtherSource, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, peerBefore := wave22BookState(t, db, tc.book), wave22BookState(t, db, peerBook.BookID)
			status, raw := post(tc.book, tc.src, tc.path, tc.url, true)
			unchanged := before == wave22BookState(t, db, tc.book) && peerBefore == wave22BookState(t, db, peerBook.BookID)
			t.Logf("HTTP=%d SQL unchanged=%t fetches=%d", status, unchanged, mock.Count())
			if status != tc.status || wave15ErrorCode(t, raw) != tc.code || !unchanged {
				t.Errorf("expected HTTP %d %s and unchanged rows, got %d %s unchanged=%t", tc.status, tc.code, status, raw, unchanged)
			}
		})
	}
	t.Run("public_mapping_and_inherited_switch", func(t *testing.T) {
		src := seedSource(t, db, user, "https://control.invalid", "{}")
		const url = "https://control.invalid/book"
		status, raw := post(book.BookID, src, "mappings", url, false)
		if status != 201 {
			t.Fatalf("mapping control %d %s", status, raw)
		}
		if got := dbString(t, db, "SELECT concat_ws('|',book_id,source_id,book_url,sync_status) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2", book.BookID, src); got != book.BookID.String()+"|"+src.String()+"|"+url+"|pending" {
			t.Fatalf("mapping readback %s", got)
		}
		insertChapters(t, db, book.BookID, src, 1, "https://control.invalid/ch%d")
		execWave14(t, db, "UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2 AND book_url=$3", book.BookID, src, url)
		before := wave22BookState(t, db, book.BookID)
		status, raw = post(book.BookID, src, "switch-source", "", true)
		if status != 200 || before != wave22BookState(t, db, book.BookID) {
			t.Fatalf("inherited preview %d %s", status, raw)
		}
	})
	if mock.Count() != 0 {
		t.Fatalf("unexpected source fetches: %d", mock.Count())
	}
}

func TestWave22CF0065RelocationIndexBounds(t *testing.T) {
	mock := newTOCMock(nil)
	ts, db := newTestServer(t, mock)
	base := ts.URL + "/api/v1"
	for _, tc := range []struct {
		name, key, strategy         string
		index, target, want, status int
	}{
		{"exact_upper", "uniquetitleabcdef", "exact", math.MaxInt32, math.MaxInt32 - 1, math.MaxInt32 - 1, 200},
		{"fuzzy_upper", "uniquetitleabcdeg", "fuzzy", math.MaxInt32 - 20, math.MaxInt32 - 1, math.MaxInt32 - 1, 200},
		{"empty_upper_neighborhood", "different", "ratio", math.MaxInt32, 0, 0, 200},
		{"zero_lower", "uniquetitleabcdef", "exact", 0, 0, 0, 200},
		{"normal_fuzzy", "uniquetitleabcdeg", "fuzzy", 1, 0, 0, 200},
		{"empty_directory", "", "", math.MaxInt32, 0, 0, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, name, pass := seedUser(t, db)
			token := login(t, base, name, pass)
			book := seedMultiSourceBook(t, db, base, token, user, "Index "+tc.name, 2, 0)
			if tc.key != "" {
				execWave14(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,$3,$3,'Target title',$4,'https://fixture.invalid/target','target-id')", book.BookID, book.OtherSource, tc.target, tc.key)
				execWave14(t, db, "UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2 AND book_url=$3", book.BookID, book.OtherSource, "http://mock-ms2.example/book/1")
			}
			endpoint := base + "/books/" + book.BookID.String()
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, endpoint+"/progress", strings.NewReader(string(mustJSON(t, map[string]any{"chapter_index": tc.index, "chapter_title": "Original title", "normalized_title": "uniquetitleabcdef", "char_offset": 42, "chapter_ratio": 0.25}))))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("If-Match", "\"1\"")
			res, err := ts.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatalf("progress fixture HTTP=%d", res.StatusCode)
			}
			if got := dbString(t, db, "SELECT concat_ws('|',chapter_index,chapter_title,normalized_title,char_offset,chapter_ratio,version) FROM reading_progress WHERE book_id=$1 AND user_id=$2", book.BookID, user); got != fmt.Sprintf("%d|Original title|uniquetitleabcdef|42|0.25000|2", tc.index) {
				t.Fatalf("progress fixture %s", got)
			}
			before := wave22BookState(t, db, book.BookID)
			status, raw := doJSON(t, http.MethodPost, endpoint+"/switch-source", token, mustJSON(t, map[string]any{"source_id": book.OtherSource, "dry_run": true}))
			unchanged := before == wave22BookState(t, db, book.BookID)
			t.Logf("index=%d HTTP=%d body=%s SQL unchanged=%t fetches=%d", tc.index, status, raw, unchanged, mock.Count())
			if status != tc.status || !unchanged {
				t.Fatalf("expected HTTP %d, state unchanged, got %d %s, unchanged=%t", tc.status, status, raw, unchanged)
			}
			if tc.status == 422 {
				if wave15ErrorCode(t, raw) != "relocation_failed" {
					t.Fatalf("wrong error %s", raw)
				}
				return
			}
			got := decodeWave14[api.SwitchSourceResult](t, raw)
			if string(got.Strategy) != tc.strategy || got.ChapterIndex != tc.want || !got.DryRun || got.SourceId != book.OtherSource || got.BookId != book.BookID || got.ChapterTitle == nil || *got.ChapterTitle != "Target title" || got.ChapterRatio != 0.25 || got.CharOffset == nil || *got.CharOffset != 0 || got.TotalChapters == nil || *got.TotalChapters != 1 {
				t.Fatalf("relocation result %s", raw)
			}
		})
	}
	if mock.Count() != 0 {
		t.Fatalf("unexpected fetches: %d", mock.Count())
	}
}

func TestWave22CF0147HealthEWMA(t *testing.T) {
	ts, db := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	user, name, pass := seedUser(t, db)
	token := login(t, base, name, pass)
	peer, _, _ := seedUser(t, db)
	ctx := t.Context()
	health := repository.NewSourceHealthRepository()
	peerSrc := seedSource(t, db, peer, "https://peer-health.invalid", "{}")
	if err := health.RecordFailure(ctx, db, peer, peerSrc, "network", "fixture", "synthetic failure", time.Minute); err != nil {
		t.Fatal(err)
	}
	const stateSQL = "SELECT concat_ws('|',respond_time,failure_count,(last_success_at IS NOT NULL)::text,(last_checked_at IS NOT NULL)::text,(SELECT count(*) FROM source_failures f WHERE f.user_id=s.user_id AND f.source_id=s.id AND f.resolved_at IS NULL),(SELECT count(*) FROM source_failures f WHERE f.user_id=s.user_id AND f.source_id=s.id AND f.resolved_at IS NOT NULL)) FROM book_sources s WHERE user_id=$1 AND id=$2"
	peerBefore := dbString(t, db, stateSQL, peer, peerSrc)
	for _, tc := range []struct {
		name, input          string
		prior, elapsed, want int32
	}{
		{"imported_large", "999999999", 999999999, 13, 750000002},
		{"int32_max", "2147483647", math.MaxInt32, math.MaxInt32, math.MaxInt32},
		{"addition_overflow", "715827882", 715827882, 5, 536870912},
		{"int32_excess", "2147483648", 0, 17, 17},
		{"negative_input_and_elapsed", "-4", 0, -7, 0},
		{"ordinary", "100", 100, 24, 81},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := "https://" + strings.ReplaceAll(tc.name, "_", "-") + ".invalid"
			data := fmt.Sprintf("[{\"bookSourceUrl\":%q,\"bookSourceName\":\"health\",\"respondTime\":%s}]", url, tc.input)
			status, raw := doJSON(t, http.MethodPost, base+"/sources/import", token, mustJSON(t, map[string]any{"format": api.LegadoJson, "data": data}))
			if status != 200 {
				t.Fatalf("source import %d %s", status, raw)
			}
			id := uuid.MustParse(dbString(t, db, "SELECT id::text FROM book_sources WHERE user_id=$1 AND book_source_url=$2", user, url))
			if err := health.RecordFailure(ctx, db, user, id, "network", "fixture", "synthetic failure", time.Minute); err != nil {
				t.Fatal(err)
			}
			before := dbString(t, db, stateSQL, user, id)
			if before != fmt.Sprintf("%d|1|false|true|1|0", tc.prior) {
				t.Fatalf("failure seed %s", before)
			}
			err := health.RecordSuccess(ctx, db, user, id, tc.elapsed)
			var pgerr *pgconn.PgError
			var state string
			if errors.As(err, &pgerr) {
				state = pgerr.Code
			}
			after := dbString(t, db, stateSQL, user, id)
			if err != nil && after != before {
				t.Errorf("arithmetic failure changed SQL state: %q -> %q", before, after)
			}
			t.Logf("before=%s after=%s SQLSTATE=%q peer_unchanged=%t", before, after, state, peerBefore == dbString(t, db, stateSQL, peer, peerSrc))
			if err != nil || after != fmt.Sprintf("%d|0|true|true|0|1", tc.want) || peerBefore != dbString(t, db, stateSQL, peer, peerSrc) {
				t.Errorf("expected EWMA=%d and resolved failure, err=%v SQL=%s", tc.want, err, after)
			}
		})
	}
}
