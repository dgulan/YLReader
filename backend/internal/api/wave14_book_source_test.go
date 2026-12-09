//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
)

func execWave14(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func decodeWave14[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode response: %v; %s", err, raw)
	}
	return value
}

func TestWave14BookCoverClear(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	peer, peerName, peerPassword := seedUser(t, pool)
	token, peerToken := login(t, base, name, password), login(t, base, peerName, peerPassword)
	const title, branch, fallback = "Wave 14 cover", "https://fixture.invalid", "https://fixture.invalid/default"
	custom := "https://fixture.invalid/custom"
	source := seedSource(t, pool, user, branch+"/owner", "{}")
	peerSource := seedSource(t, pool, peer, branch+"/peer", "{}")
	_, other := createBook(t, base, peerToken, title+" with-default", peerSource, branch+"/peer/book")
	execWave14(t, pool, "UPDATE books SET custom_cover_url=$1 WHERE user_id=$2 AND id=$3", custom, peer, other.ID)
	for _, defaultPresent := range []bool{true, false} {
		caseName := "no-default"
		var defaultCover *string
		if defaultPresent {
			caseName, defaultCover = "with-default", new(string)
			*defaultCover = fallback
		}
		t.Run(caseName, func(t *testing.T) {
			status, book := createBook(t, base, token, title+" "+caseName, source, branch+"/"+caseName)
			if status != http.StatusCreated || book.ID == uuid.Nil {
				t.Fatalf("book fixture status=%d", status)
			}
			if defaultPresent && (book.Name != other.Name || book.ID == other.ID) {
				t.Fatal("same-name peer book fixture must have a distinct ID")
			}
			execWave14(t, pool, "UPDATE books SET cover_url=$1,intro='fixture intro' WHERE user_id=$2 AND id=$3", defaultCover, user, book.ID)
			endpoint := base + "/books/" + book.ID.String()
			get := func() api.Book {
				t.Helper()
				code, body := doJSON(t, http.MethodGet, endpoint, token, nil)
				if code != http.StatusOK {
					t.Fatalf("read book: %d %s", code, body)
				}
				return decodeWave14[api.Book](t, body)
			}
			check := func(want *string, version int) {
				t.Helper()
				var stored *string
				var v int
				if err := pool.QueryRow(t.Context(), "SELECT custom_cover_url,version FROM books WHERE user_id=$1 AND id=$2", user, book.ID).Scan(&stored, &v); err != nil {
					t.Fatal(err)
				}
				same := func(a, b *string) bool {
					return a == nil && b == nil || a != nil && b != nil && *a == *b
				}
				got := get()
				if !same(stored, want) || !same(got.CustomCoverUrl, want) || got.Version != version || v != version ||
					got.Id != book.ID || got.Name != book.Name || got.Intro == nil || *got.Intro != "fixture intro" {
					t.Errorf("persisted/API cover match=%t/%t sql_null=%t version=%d/%d expected=%d",
						same(stored, want), same(got.CustomCoverUrl, want), stored == nil, v, got.Version, version)
				}
				code, body := doJSON(t, http.MethodGet, base+"/books", token, nil)
				if code != http.StatusOK {
					t.Fatalf("bookshelf: %d %s", code, body)
				}
				page := decodeWave14[struct{ Items []api.Book }](t, body)
				for _, item := range page.Items {
					if item.Id == other.ID {
						t.Fatal("peer book leaked to owner")
					}
					if item.Id != book.ID {
						continue
					}
					effective := want
					if effective == nil {
						effective = defaultCover
					}
					if !same(item.CoverUrl, effective) {
						t.Errorf("bookshelf effective cover matches=%t, empty=%t, expects default=%t", same(item.CoverUrl, effective), item.CoverUrl != nil && *item.CoverUrl == "", defaultPresent)
					}
					return
				}
				t.Fatal("owned book is absent from bookshelf")
			}
			patch := func(who string, fields map[string]any, expected int) []byte {
				t.Helper()
				actual, data := doJSON(t, http.MethodPatch, endpoint, who, mustJSON(t, fields))
				if actual != expected {
					t.Fatalf("book patch status=%d want=%d: %s", actual, expected, data)
				}
				return data
			}
			version := get().Version
			check(nil, version)
			patch(token, map[string]any{"version": version, "custom_cover_url": custom}, 200)
			version++
			check(&custom, version)
			patch(token, map[string]any{"version": version}, 200)
			version++
			check(&custom, version)
			patch(token, map[string]any{"version": version, "custom_cover_url": nil}, 200)
			version++
			check(&custom, version)
			whitespace := " "
			patch(token, map[string]any{"version": version, "custom_cover_url": whitespace}, 200)
			version++
			check(&whitespace, version)
			patch(token, map[string]any{"version": version - 1, "custom_cover_url": ""}, 409)
			patch(peerToken, map[string]any{"version": version, "custom_cover_url": ""}, 404)
			check(&whitespace, version)
			result := decodeWave14[api.Book](t, patch(token, map[string]any{"version": version, "custom_cover_url": ""}, 200))
			if result.CustomCoverUrl != nil || result.Version != version+1 {
				t.Errorf("clear response sql-null projection=%t version=%d", result.CustomCoverUrl == nil, result.Version)
			}
			check(nil, version+1)
			t.Logf("explicit empty PATCH, default_present=%t, version %d→%d; null and omission kept current value", defaultPresent, version, version+1)
		})
	}
	if dbString(t, pool, "SELECT custom_cover_url FROM books WHERE user_id=$1 AND id=$2", peer, other.ID) != custom {
		t.Fatal("peer book changed")
	}
}

func TestWave14SourceEditConflictHTTP(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	peer, peerName, peerPassword := seedUser(t, pool)
	token, peerToken := login(t, base, name, password), login(t, base, peerName, peerPassword)
	const duplicate, unique = "https://fixture.invalid/duplicate", "https://fixture.invalid/peer-only"
	src := seedSource(t, pool, user, "https://fixture.invalid/original", "{}")
	seedSource(t, pool, user, duplicate, "{}")
	seedSource(t, pool, peer, unique, "{}")
	endpoint := base + "/sources/" + src.String()
	get := func() api.Source {
		t.Helper()
		code, body := doJSON(t, http.MethodGet, endpoint, token, nil)
		if code != 200 {
			t.Fatalf("GET source: %d %s", code, body)
		}
		return decodeWave14[api.Source](t, body)
	}
	edit := func(who, url string, version int) (int, []byte) {
		t.Helper()
		return doJSON(t, http.MethodPut, endpoint, who, mustJSON(t, map[string]any{"version": version, "book_source_url": url}))
	}
	before := get()
	code, raw := edit(token, duplicate, before.Version)
	t.Logf("same-tenant duplicate HTTP %d", code)
	if code != 409 || !strings.Contains(string(raw), `"code":"conflict"`) ||
		strings.Contains(string(raw), "23505") || strings.Contains(string(raw), "uq_book_sources_user_url") {
		t.Errorf("duplicate public response=%d %s", code, raw)
	}
	after := get()
	if after.Version != before.Version || after.BookSourceUrl != before.BookSourceUrl || after.Id != src {
		t.Fatal("duplicate request changed the persisted source")
	}
	if code, body := edit(token, unique, before.Version); code != 200 || decodeWave14[api.Source](t, body).BookSourceUrl != unique {
		t.Fatalf("peer-only URL should be accepted: %d %s", code, body)
	}
	if code, _ := edit(token, duplicate, before.Version); code != 409 {
		t.Errorf("stale edit status=%d", code)
	}
	if code, _ := edit(peerToken, duplicate, before.Version+1); code != 404 {
		t.Errorf("foreign edit status=%d", code)
	}
	if final := get(); final.Version != before.Version+1 || final.BookSourceUrl != unique {
		t.Fatal("rejected edits changed the saved URL/version")
	}
}

// TestWave14DeleteActiveSource uses real HTTP and independent committed reads.
func TestWave14DeleteActiveSource(t *testing.T) {
	server, pool := newTestServer(t, newTOCMock(nil))
	base := server.URL + "/api/v1"
	user, name, password := seedUser(t, pool)
	peer, peerName, peerPassword := seedUser(t, pool)
	token, peerToken := login(t, base, name, password), login(t, base, peerName, peerPassword)
	seed := func(owner uuid.UUID, suffix string) uuid.UUID {
		return seedSource(t, pool, owner, "https://fixture.invalid/"+suffix, "{}")
	}
	active, backup, unused, alternate := seed(user, "active"), seed(user, "backup"), seed(user, "unused"), seed(user, "alternate")
	other := seed(peer, "active")
	newBook := func(who, title string, source uuid.UUID) uuid.UUID {
		t.Helper()
		status, book := createBook(t, base, who, title, source, "https://fixture.invalid/book/"+title)
		if status != 201 {
			t.Fatalf("book fixture status=%d", status)
		}
		return book.ID
	}
	first, second := newBook(token, "First", active), newBook(token, "Second", active)
	safe := newBook(token, "Other", alternate)
	peerBook := newBook(peerToken, "First", other)
	execWave14(t, pool, `INSERT INTO book_source_mappings(book_id,source_id,book_url,sync_status)
		VALUES ($1,$2,'https://fixture.invalid/backup/book','pending'),($3,$4,'https://fixture.invalid/alternate/book','pending')`,
		first, backup, first, alternate)
	insertChapters(t, pool, first, active, 3, "https://fixture.invalid/c/%d")
	insertChapters(t, pool, first, alternate, 2, "https://fixture.invalid/a/%d")
	execWave14(t, pool, `INSERT INTO reading_progress(user_id,book_id,chapter_index,char_offset,version)
		VALUES ($1,$2,1,27,7)`, user, first)
	execWave14(t, pool, `INSERT INTO chapter_source_overrides(user_id,book_id,chapter_index,source_id,chapter_url,chapter_title,normalized_title,status)
		VALUES ($1,$2,0,$3,'https://fixture.invalid/use-active','Old','old','active'),
		       ($1,$2,1,$4,'https://fixture.invalid/use-alternate','Keep','keep','active')`, user, first, active, alternate)
	execWave14(t, pool, `INSERT INTO jobs(user_id,type,status,payload) VALUES ($1,'full_cache','queued',jsonb_build_object('source_id',$2::text,'book_id',$3::text))`, user, active, first)
	deleteSource := func(who string, id uuid.UUID) int {
		t.Helper()
		status, body := doJSON(t, http.MethodDelete, base+"/sources/"+id.String(), who, nil)
		t.Logf("DELETE source %s → %d %s", id, status, body)
		return status
	}
	for _, source := range []uuid.UUID{unused, backup} {
		if status := deleteSource(token, source); status != 204 {
			t.Fatalf("unreferenced or backup source: %d", status)
		}
	}
	if status := deleteSource(peerToken, active); status != 404 {
		t.Fatalf("cross-tenant delete: %d", status)
	}
	if status := deleteSource(token, active); status != 204 {
		t.Fatalf("active-source delete: %d, want 204", status)
	}
	if status := deleteSource(token, active); status != 404 {
		t.Fatalf("repeat delete: %d", status)
	}
	if n := dbInt(t, pool, `SELECT count(*) FROM books WHERE user_id=$1 AND id IN ($2,$3) AND active_source_id IS NULL AND active_book_url IS NULL`, user, first, second); n != 2 {
		t.Fatalf("detached books=%d", n)
	}
	if got := dbString(t, pool, `SELECT (to_jsonb(r)->>'char_offset') || '/' || (to_jsonb(r)->>'version') FROM reading_progress r WHERE user_id=$1 AND book_id=$2`, user, first); got != "27/7" {
		t.Fatalf("progress changed: %s", got)
	}
	for _, control := range []struct {
		query string
		want  int
	}{
		{`SELECT count(*) FROM book_sources WHERE id=$1`, 0},
		{`SELECT count(*) FROM book_source_mappings WHERE source_id=$1`, 0},
		{`SELECT count(*) FROM chapters WHERE source_id=$1`, 0},
		{`SELECT count(*) FROM chapter_source_overrides WHERE source_id=$1`, 0},
		{`SELECT count(*) FROM jobs WHERE payload->>'source_id'=$1::text AND status='queued'`, 1},
	} {
		if got := dbInt(t, pool, control.query, active); got != control.want {
			t.Errorf("deleted-source state = %d, want %d (%s)", got, control.want, control.query)
		}
	}
	if dbInt(t, pool, `SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2`, first, alternate) != 2 ||
		dbInt(t, pool, `SELECT count(*) FROM chapter_source_overrides WHERE book_id=$1 AND source_id=$2`, first, alternate) != 1 ||
		dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, first, alternate) != 1 ||
		dbString(t, pool, `SELECT active_source_id::text FROM books WHERE id=$1`, safe) != alternate.String() ||
		dbString(t, pool, `SELECT active_source_id::text FROM books WHERE id=$1`, peerBook) != other.String() {
		t.Fatal("unrelated catalogue, override, mapping or book changed")
	}
	status, body := doJSON(t, http.MethodGet, base+"/books?needs_source=true", token, nil)
	page := decodeWave14[bookPage](t, body)
	if status != 200 || page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("needs_source shelf response=%d %+v", status, page)
	}
	for _, item := range page.Items {
		if (item.ID != first && item.ID != second) || item.NeedsSource == nil || !*item.NeedsSource {
			t.Fatalf("wrong book needs source: %+v", item)
		}
	}
	t.Log("two committed books detached, progress and job preserved, only deleted source relations cascaded")
}
