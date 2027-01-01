//go:build integration

package api_test

import (
	"net/http"
	"testing"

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
