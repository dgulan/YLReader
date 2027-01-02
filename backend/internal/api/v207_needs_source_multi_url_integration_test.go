//go:build integration

package api_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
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

// Cover lookup releases both locks. Recovery must survive the gap even though
// the second transaction only ever sees an active book.
func TestNEW24RecoverySurvivesCoverLookup(t *testing.T) {
	const url1 = "https://new24-b.fixture.invalid/book/1"
	const url2 = "https://new24-b.fixture.invalid/book/2"
	const urlC = "https://new24-c.fixture.invalid/book/1"
	started, resume := make(chan struct{}, 1), make(chan struct{})
	ft := mockFetcher{fn: func(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
		if target == url2 {
			started <- struct{}{}
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<p>No cover</p>")}, nil
	}}
	ts, pool := newTestServerOpt(t, ft, func(d *api.Deps) {
		d.Books.WithFetcher(ft, sandbox.New(sandbox.Config{}, nil))
	})
	base := ts.URL + "/api/v1"
	uid, user, password := seedUser(t, pool)
	token := login(t, base, user, password)
	a := seedSource(t, pool, uid, "https://new24-a.fixture.invalid", "{}")
	b := seedSource(t, pool, uid, "https://new24-b.fixture.invalid", "{}")
	c := seedSource(t, pool, uid, "https://new24-c.fixture.invalid", "{}")
	payload := func(src uuid.UUID, url string) []byte {
		return mustJSON(t, map[string]any{"name": "封面补全期间换源", "author": "甲", "source_id": src, "book_url": url})
	}
	code, raw := doJSON(t, http.MethodPost, base+"/books", token, payload(a, "https://new24-a.fixture.invalid/book"))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, raw)
	}
	id := decodeWave14[api.Book](t, raw).Id
	path := base + "/books/" + id.String()
	if st, body := doJSON(t, http.MethodDelete, base+"/sources/"+a.String(), token, nil); st != http.StatusNoContent {
		t.Fatalf("detach: %d %s", st, body)
	}

	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	delayed := make(chan int, 1)
	request := payload(b, url2)
	go func() {
		st, _ := doJSON(t, http.MethodPost, base+"/books", token, request)
		delayed <- st
	}()
	select {
	case <-started:
	case st := <-delayed:
		t.Fatalf("unexpected early add: %d", st)
	case <-time.After(5 * time.Second):
		t.Fatal("cover fetch did not start")
	}
	post := func(endpoint string, src uuid.UUID, url string, want int) {
		t.Helper()
		body := mustJSON(t, map[string]any{"source_id": src, "book_url": url})
		if st, raw := doJSON(t, http.MethodPost, path+endpoint, token, body); st != want {
			t.Fatalf("%s: %d %s", endpoint, st, raw)
		}
	}
	for _, pair := range []struct {
		src uuid.UUID
		url string
	}{{b, url1}, {c, urlC}} {
		post("/mappings", pair.src, pair.url, http.StatusCreated)
		execWave14(t, pool, `INSERT INTO chapters(book_id,source_id,sort_order,chapter_index,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'第一章','n:1:第一章',$3,md5($3))`, id, pair.src, pair.url+"/1")
		execWave14(t, pool, `UPDATE book_source_mappings SET last_synced_at=now(),total_chapters=1 WHERE book_id=$1 AND source_id=$2`, id, pair.src)
	}
	post("/switch-source", b, url1, http.StatusOK)
	release()
	select {
	case st := <-delayed:
		if st != http.StatusConflict {
			t.Errorf("late add: %d, want 409", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late add did not return")
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE book_id=$1 AND source_id=$2`, id, b); got != 1 {
		t.Errorf("B has %d mappings, want 1", got)
	}
	post("/switch-source", c, urlC, http.StatusOK)
	post("/switch-source", b, url1, http.StatusOK)
}

// A-NEW-36: Disabling a source during the cover lookup window of a brand-new
// book creation must prevent committing an active mapping to the disabled source.
func TestNEW36NewBookDisabledSourceDuringCoverFetch(t *testing.T) {
	const bookURL = "https://new36-src.fixture.invalid/book/1"
	started, resume := make(chan struct{}, 1), make(chan struct{})
	ft := mockFetcher{fn: func(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
		if target == bookURL {
			started <- struct{}{}
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<p>No cover</p>")}, nil
	}}
	ts, pool := newTestServerOpt(t, ft, func(d *api.Deps) {
		d.Books.WithFetcher(ft, sandbox.New(sandbox.Config{}, nil))
	})
	base := ts.URL + "/api/v1"
	uid, user, password := seedUser(t, pool)
	token := login(t, base, user, password)
	srcID := seedSource(t, pool, uid, "https://new36-src.fixture.invalid", "{}")

	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	resultCh := make(chan int, 1)
	payload := mustJSON(t, map[string]any{
		"name":      "新建书籍并发禁源",
		"author":    "作者甲",
		"source_id": srcID,
		"book_url":  bookURL,
	})
	go func() {
		st, _ := doJSON(t, http.MethodPost, base+"/books", token, payload)
		resultCh <- st
	}()
	select {
	case <-started:
	case st := <-resultCh:
		t.Fatalf("unexpected early create response: %d", st)
	case <-time.After(5 * time.Second):
		t.Fatal("cover fetch did not start")
	}

	// Disable the source while cover lookup is in flight.
	ver := dbInt(t, pool, `SELECT version FROM book_sources WHERE id=$1 AND user_id=$2`, srcID, uid)
	if st, raw := doJSON(t, http.MethodPut, base+"/sources/"+srcID.String(), token, mustJSON(t, map[string]any{
		"version": ver,
		"enabled": false,
	})); st != http.StatusOK {
		t.Fatalf("disable source: %d %s", st, raw)
	}
	release()

	select {
	case st := <-resultCh:
		if st != http.StatusBadRequest {
			t.Fatalf("create with disabled source status=%d want 400", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("create did not return")
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM books WHERE user_id=$1`, uid); got != 0 {
		t.Fatalf("books count=%d want 0 after source disabled", got)
	}
	if got := dbInt(t, pool, `SELECT count(*) FROM book_source_mappings WHERE source_id=$1`, srcID); got != 0 {
		t.Fatalf("mappings count=%d want 0 for disabled source", got)
	}
}

// A-NEW-37: A slow content fetch must not write a deferred char_offset after
// an active chapter override has taken over that chapter.
func TestNEW37DeferredOffsetSkippedAfterConcurrentOverride(t *testing.T) {
	const origChURL = "https://new37-a.fixture.invalid/ch/1"
	const ovChURL = "https://new37-b.fixture.invalid/ch/1"
	started, resume := make(chan struct{}, 1), make(chan struct{})
	ft := mockFetcher{fn: func(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
		if target == origChURL {
			started <- struct{}{}
			select {
			case <-resume:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &fetcher.Response{
				StatusCode: 200,
				FinalURL:   target,
				Body:       []byte("<article>" + strings.Repeat("原正文段落内容。", 40) + "</article>"),
			}, nil
		}
		if target == ovChURL {
			return &fetcher.Response{
				StatusCode: 200,
				FinalURL:   target,
				Body:       []byte("<article>覆盖后的全新章节正文内容。</article>"),
			}, nil
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte("<article>ok</article>")}, nil
	}}
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	uid, user, password := seedUser(t, pool)
	token := login(t, base, user, password)
	rules := `{"ruleContent":{"content":"article@text"}}`
	srcA := seedSource(t, pool, uid, "https://new37-a.fixture.invalid", rules)
	srcB := seedSource(t, pool, uid, "https://new37-b.fixture.invalid", rules)

	st, raw := doJSON(t, http.MethodPost, base+"/books", token, mustJSON(t, map[string]any{
		"name":      "延迟偏移覆盖竞态",
		"author":    "作者乙",
		"source_id": srcA,
		"book_url":  "https://new37-a.fixture.invalid/book/1",
		"cover_url": "https://new37-a.fixture.invalid/cover.jpg",
	}))
	if st != http.StatusCreated {
		t.Fatalf("create book: %d %s", st, raw)
	}
	book := decodeWave14[api.Book](t, raw)
	execWave14(t, pool, `INSERT INTO chapters(book_id,source_id,sort_order,chapter_index,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'第一章','n:1:第一章',$3,md5($3))`, book.Id, srcA, origChURL)
	execWave14(t, pool, `UPDATE book_source_mappings SET last_synced_at=now(),total_chapters=1 WHERE book_id=$1 AND source_id=$2`, book.Id, srcA)
	execWave14(t, pool, `INSERT INTO reading_progress(user_id,book_id,chapter_index,chapter_title,normalized_title,char_offset,chapter_ratio,progress_percent,version) VALUES($1,$2,0,'第一章','n:1:第一章',0,0.5,50,3)`, uid, book.Id)

	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	contentDone := make(chan int, 1)
	go func() {
		code, _ := doJSON(t, http.MethodGet, base+"/books/"+book.Id.String()+"/content?chapter_index=0", token, nil)
		contentDone <- code
	}()
	select {
	case <-started:
	case code := <-contentDone:
		t.Fatalf("unexpected early content response: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("content fetch did not start")
	}

	// Commit an active chapter override while original content fetch is in flight.
	if code, body := doJSON(t, http.MethodPost, base+"/books/"+book.Id.String()+"/chapters/0/override", token, mustJSON(t, map[string]any{
		"source_id":   srcB,
		"chapter_url": ovChURL,
	})); code != http.StatusOK {
		t.Fatalf("set override: %d %s", code, body)
	}
	release()

	select {
	case code := <-contentDone:
		if code != http.StatusOK {
			t.Fatalf("content response=%d want 200", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("content request did not finish")
	}

	if got := dbInt(t, pool, `SELECT char_offset FROM reading_progress WHERE user_id=$1 AND book_id=$2`, uid, book.Id); got != 0 {
		t.Fatalf("deferred char_offset=%d want 0 after concurrent chapter override", got)
	}
	if got := dbInt(t, pool, `SELECT version FROM reading_progress WHERE user_id=$1 AND book_id=$2`, uid, book.Id); got != 3 {
		t.Fatalf("progress version=%d want 3 after skipped deferred offset", got)
	}
}
