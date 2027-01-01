//go:build integration

package api_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/api"
)

func TestNEW10NeedsSourceRejectsSameSourceDifferentURL(t *testing.T) {
	t.Parallel()
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	srcA := seedSource(t, pool, uid, "https://new10-a.fixture.invalid", "{}")
	srcB := seedSource(t, pool, uid, "https://new10-b.fixture.invalid", "{}")
	srcC := seedSource(t, pool, uid, "https://new10-c.fixture.invalid", "{}")

	// 1. Add online book on active source A, plus standby mapping on source B URL1.
	status, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
		"name":      "从金刚功开始肉身成圣",
		"author":    "作者：不偷半日闲",
		"source_id": srcA,
		"book_url":  "https://new10-a.fixture.invalid/book/1",
	}))
	if status != http.StatusCreated {
		t.Fatalf("create book status=%d body=%s", status, raw)
	}
	book := decodeWave14[api.Book](t, raw)

	urlB1 := "https://new10-b.fixture.invalid/book/url1"
	urlB2 := "https://new10-b.fixture.invalid/book/url2"
	status, raw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
		"source_id": srcB,
		"book_url":  urlB1,
	}))
	if status != http.StatusCreated {
		t.Fatalf("add standby mapping status=%d body=%s", status, raw)
	}

	// 2. Delete active source A -> book becomes needs_source=true (active_source_id=NULL).
	status, raw = doJSON(t, http.MethodDelete, base+"/sources/"+srcA.String(), token, nil)
	if status != http.StatusNoContent {
		t.Fatalf("delete source A status=%d body=%s", status, raw)
	}

	// 3. Hidden-book POST /books merge with source B URL2 MUST be rejected (409) and keep only URL1.
	status, raw = doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
		"name":      "从金刚功开始肉身成圣",
		"author":    "不偷半日闲",
		"source_id": srcB,
		"book_url":  urlB2,
	}))
	if status != http.StatusConflict {
		t.Fatalf("POST /books same-source different URL on needs_source book: status=%d want 409 body=%s", status, raw)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcB); got != 1 {
		t.Fatalf("source B mapping count = %d, want 1", got)
	}
	if got := dbString(t, pool, `SELECT book_url FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcB); got != urlB1 {
		t.Fatalf("source B mapping url = %q, want %q", got, urlB1)
	}

	// 4. POST /books with source B URL1 (exact existing binding) stays idempotent 200 with needs_source=true.
	status, raw = doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
		"name":      "从金刚功开始肉身成圣",
		"author":    "不偷半日闲",
		"source_id": srcB,
		"book_url":  urlB1,
	}))
	if status != http.StatusOK {
		t.Fatalf("POST /books same-source same URL status=%d want 200 body=%s", status, raw)
	}
	merged := decodeWave14[api.Book](t, raw)
	if merged.NeedsSource == nil || !*merged.NeedsSource {
		t.Fatalf("merged needs_source = %v, want true", merged.NeedsSource)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcB); got != 1 {
		t.Fatalf("source B mapping count after idempotent merge = %d, want 1", got)
	}

	// 5. POST /books/{id}/mappings with source B URL2 MUST also be rejected (409).
	status, raw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
		"source_id": srcB,
		"book_url":  urlB2,
	}))
	if status != http.StatusConflict {
		t.Fatalf("POST /mappings same-source different URL on needs_source book: status=%d want 409 body=%s", status, raw)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcB); got != 1 {
		t.Fatalf("source B mapping count after POST /mappings = %d, want 1", got)
	}

	// 6. Adding a brand-new source C on the needs_source book succeeds (201), and a second URL on C is rejected (409).
	status, raw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
		"source_id": srcC,
		"book_url":  "https://new10-c.fixture.invalid/book/1",
	}))
	if status != http.StatusCreated {
		t.Fatalf("POST /mappings new source C status=%d want 201 body=%s", status, raw)
	}
	status, raw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
		"source_id": srcC,
		"book_url":  "https://new10-c.fixture.invalid/book/2",
	}))
	if status != http.StatusConflict {
		t.Fatalf("POST /mappings second URL on source C status=%d want 409 body=%s", status, raw)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcC); got != 1 {
		t.Fatalf("source C mapping count = %d, want 1", got)
	}
	_ = uuid.Nil
}

func TestNEW15SwitchAndAlternateURLRaceNoDualURL(t *testing.T) {
	t.Parallel()
	for _, viaAddBook := range []bool{false, true} {
		name := "via_add_mapping"
		if viaAddBook {
			name = "via_add_book"
		}
		t.Run(name, func(t *testing.T) {
			ts, pool := newTestServer(t, nil)
			base := ts.URL + "/api/v1"
			uid, username, password := seedUser(t, pool)
			token := login(t, base, username, password)

			srcA := seedSource(t, pool, uid, "https://new15-a.fixture.invalid", "{}")
			srcB := seedSource(t, pool, uid, "https://new15-b.fixture.invalid", "{}")
			srcC := seedSource(t, pool, uid, "https://new15-c.fixture.invalid", "{}")

			status, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
				"name":      "并发换源防双址-" + name,
				"author":    "作者甲",
				"source_id": srcA,
				"book_url":  "https://new15-a.fixture.invalid/book/1",
			}))
			if status != http.StatusCreated {
				t.Fatalf("create book status=%d body=%s", status, raw)
			}
			book := decodeWave14[api.Book](t, raw)

			urlB1 := "https://new15-b.fixture.invalid/book/url1"
			urlB2 := "https://new15-b.fixture.invalid/book/url2"
			urlC1 := "https://new15-c.fixture.invalid/book/url1"
			for _, pair := range []struct {
				sid uuid.UUID
				u   string
			}{{srcB, urlB1}, {srcC, urlC1}} {
				status, raw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
					"source_id": pair.sid,
					"book_url":  pair.u,
				}))
				if status != http.StatusCreated {
					t.Fatalf("add mapping status=%d body=%s", status, raw)
				}
				execWave14(t, pool, `INSERT INTO chapters(book_id,source_id,sort_order,chapter_index,title,normalized_title,url,url_hash,is_volume) VALUES($1,$2,0,0,'第一章','n:1:第一章',$3,md5($3),false)`, book.Id, pair.sid, pair.u+"/ch1")
				execWave14(t, pool, `UPDATE book_source_mappings SET last_synced_at=now(), total_chapters=1 WHERE book_id=$1 AND source_id=$2 AND book_url=$3`, book.Id, pair.sid, pair.u)
			}

			// Delete active source A so book enters needs_source state.
			status, raw = doJSON(t, http.MethodDelete, base+"/sources/"+srcA.String(), token, nil)
			if status != http.StatusNoContent {
				t.Fatalf("delete source A status=%d body=%s", status, raw)
			}

			// Hold FOR UPDATE on the book row so both Switch(URL1) and Add(URL2) observe needs_source=true
			// and queue behind the book lock before Switch commits.
			lockTx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatalf("begin lock tx: %v", err)
			}
			defer func() { _ = lockTx.Rollback(context.Background()) }()
			var lockedID uuid.UUID
			if err := lockTx.QueryRow(t.Context(), `SELECT id FROM books WHERE id=$1 FOR UPDATE`, book.Id).Scan(&lockedID); err != nil {
				t.Fatalf("lock book row: %v", err)
			}

			var swStatus, addStatus int
			var swRaw, addRaw []byte
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				swStatus, swRaw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/switch-source", token, mustJSON(t, map[string]any{
					"source_id": srcB,
					"book_url":  urlB1,
					"dry_run":   false,
				}))
			}()
			go func() {
				defer wg.Done()
				if viaAddBook {
					addStatus, addRaw = doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
						"name":      "并发换源防双址-" + name,
						"author":    "作者甲",
						"source_id": srcB,
						"book_url":  urlB2,
					}))
				} else {
					addStatus, addRaw = doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/mappings", token, mustJSON(t, map[string]any{
						"source_id": srcB,
						"book_url":  urlB2,
					}))
				}
			}()

			// Wait until both requests are queued on the row lock.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if dbInt(t, pool, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%FOR UPDATE%'`) >= 2 {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := lockTx.Commit(t.Context()); err != nil {
				t.Fatalf("release lock tx: %v", err)
			}
			wg.Wait()

			if swStatus != http.StatusOK {
				t.Fatalf("Switch(URL1) status=%d want 200 body=%s", swStatus, swRaw)
			}
			if addStatus != http.StatusConflict {
				t.Fatalf("Add(URL2) status=%d want 409 body=%s", addStatus, addRaw)
			}
			if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, book.Id, srcB); got != 1 {
				t.Fatalf("srcB mapping count = %d, want 1", got)
			}

			// Verify switching away to C and back to B still succeeds cleanly (no dual-URL 422).
			if st, body := doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/switch-source", token, mustJSON(t, map[string]any{
				"source_id": srcC,
				"book_url":  urlC1,
				"dry_run":   false,
			})); st != http.StatusOK {
				t.Fatalf("switch to C status=%d body=%s", st, body)
			}
			if st, body := doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/switch-source", token, mustJSON(t, map[string]any{
				"source_id": srcB,
				"book_url":  urlB1,
				"dry_run":   false,
			})); st != http.StatusOK {
				t.Fatalf("switch back to B status=%d body=%s", st, body)
			}
		})
	}
}

func TestNEW17ConcurrentRenameDoesNotAttachMappingToRenamedBook(t *testing.T) {
	t.Parallel()
	ts, pool := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	srcA := seedSource(t, pool, uid, "https://new17-a.fixture.invalid", "{}")
	srcB := seedSource(t, pool, uid, "https://new17-b.fixture.invalid", "{}")

	status, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
		"name":      "旧书名十七",
		"author":    "作者甲",
		"source_id": srcA,
		"book_url":  "https://new17-a.fixture.invalid/book/old",
	}))
	if status != http.StatusCreated {
		t.Fatalf("create book status=%d body=%s", status, raw)
	}
	original := decodeWave14[api.Book](t, raw)

	// Start a rename transaction that updates normalized_name and holds the row lock before commit.
	renameTx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("begin rename tx: %v", err)
	}
	defer func() { _ = renameTx.Rollback(context.Background()) }()
	if _, err := renameTx.Exec(t.Context(),
		`UPDATE books SET name='新书名十七', normalized_name='新书名十七' WHERE id=$1 AND user_id=$2`,
		original.Id, uid); err != nil {
		t.Fatalf("update book name: %v", err)
	}

	var addStatus int
	var addRaw []byte
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		addStatus, addRaw = doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
			"name":      "旧书名十七",
			"author":    "作者甲",
			"source_id": srcB,
			"book_url":  "https://new17-b.fixture.invalid/book/new",
		}))
	}()

	// Wait until POST /books has looked up the pre-rename book and blocked on its row lock.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if dbInt(t, pool, `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%FOR UPDATE%'`) >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := renameTx.Commit(t.Context()); err != nil {
		t.Fatalf("commit rename tx: %v", err)
	}
	wg.Wait()

	if addStatus != http.StatusCreated {
		t.Fatalf("POST /books after concurrent rename: status=%d want 201 body=%s", addStatus, addRaw)
	}
	created := decodeWave14[api.Book](t, addRaw)
	if created.Id == original.Id {
		t.Fatalf("POST /books merged into renamed book %s instead of creating distinct book", original.Id)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, original.Id, srcB); got != 0 {
		t.Fatalf("renamed book wrongly received srcB mapping count=%d", got)
	}
}
