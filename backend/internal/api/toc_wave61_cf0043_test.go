//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
)

// w61LoopbackFetcher forwards synthetic book source requests exclusively to a
// test-owned loopback httptest.Server without altering production Fetcher SSRF policy.
type w61LoopbackFetcher struct {
	allowedHost string
	client      *http.Client
	mu          sync.Mutex
	calls       []string
}

func newW61LoopbackFetcher(ts *httptest.Server) *w61LoopbackFetcher {
	u, err := url.Parse(ts.URL)
	if err != nil {
		panic(err)
	}
	return &w61LoopbackFetcher{
		allowedHost: u.Host,
		client:      ts.Client(),
	}
}

func (f *w61LoopbackFetcher) Get(ctx context.Context, rawURL string, h http.Header) (*fetcher.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host != f.allowedHost {
		return nil, fmt.Errorf("w61 loopback fetcher rejected non-synthetic target %q", rawURL)
	}
	f.mu.Lock()
	f.calls = append(f.calls, rawURL)
	f.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, vals := range h {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return &fetcher.Response{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       body,
		FinalURL:   resp.Request.URL.String(),
	}, nil
}

type w61SyntheticSite struct {
	srv   *httptest.Server
	mu    sync.RWMutex
	pages map[string]string
}

func newW61SyntheticSite(t *testing.T) *w61SyntheticSite {
	t.Helper()
	site := &w61SyntheticSite{pages: make(map[string]string)}
	site.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		site.mu.RLock()
		body, ok := site.pages[r.URL.Path]
		site.mu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(site.srv.Close)
	return site
}

func (s *w61SyntheticSite) SetPage(path, html string) {
	s.mu.Lock()
	s.pages[path] = html
	s.mu.Unlock()
}

func (s *w61SyntheticSite) SetTOC(path string, slugs []string) {
	var b strings.Builder
	b.WriteString(`<html><body><ul class="list">`)
	for _, slug := range slugs {
		fmt.Fprintf(&b, `<li><a href="/s1/ch/%s">Chapter %s</a></li>`, slug, slug)
	}
	b.WriteString(`</ul></body></html>`)
	s.SetPage(path, b.String())
}

func (s *w61SyntheticSite) SetContent(path, text string) {
	s.SetPage(path, fmt.Sprintf(`<html><body><div id="content"><p>%s</p></div></body></html>`, text))
}

func (s *w61SyntheticSite) URL(path string) string {
	return s.srv.URL + path
}

type w61ChapterRow struct {
	Index     int
	SortOrder int
	Title     string
	URL       string
}

type w61OverrideRow struct {
	ID           uuid.UUID
	SourceID     uuid.UUID
	ChapterIndex int
	ChapterURL   string
	Status       string
}

type w61ProgressRow struct {
	ChapterIndex int
	CharOffset   int
	Version      int
	ChapterTitle string
}

type w61BookmarkRow struct {
	ID           uuid.UUID
	ChapterIndex int
	CharOffset   int
}

func w61ReadChapters(t *testing.T, pool *pgxpool.Pool, bookID, sourceID uuid.UUID) []w61ChapterRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT chapter_index, sort_order, title, url
		FROM chapters
		WHERE book_id = $1 AND source_id = $2 AND chapter_index IS NOT NULL
		ORDER BY sort_order ASC`, bookID, sourceID)
	if err != nil {
		t.Fatalf("read chapters: %v", err)
	}
	defer rows.Close()
	var out []w61ChapterRow
	for rows.Next() {
		var r w61ChapterRow
		if err := rows.Scan(&r.Index, &r.SortOrder, &r.Title, &r.URL); err != nil {
			t.Fatalf("scan chapter: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate chapters: %v", err)
	}
	return out
}

func w61ChapterURLs(rows []w61ChapterRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.URL
	}
	return out
}

func w61ExpectedS1URLs(site *w61SyntheticSite, slugs []string) []string {
	out := make([]string, len(slugs))
	for i, slug := range slugs {
		out[i] = site.URL("/s1/ch/" + slug)
	}
	return out
}

func w61ReadOverride(t *testing.T, pool *pgxpool.Pool, bookID uuid.UUID, chapterIndex int) w61OverrideRow {
	t.Helper()
	var r w61OverrideRow
	err := pool.QueryRow(context.Background(), `
		SELECT id, source_id, chapter_index, chapter_url, status
		FROM chapter_source_overrides
		WHERE book_id = $1 AND chapter_index = $2`, bookID, chapterIndex).
		Scan(&r.ID, &r.SourceID, &r.ChapterIndex, &r.ChapterURL, &r.Status)
	if err != nil {
		t.Fatalf("read override (book=%s idx=%d): %v", bookID, chapterIndex, err)
	}
	return r
}

func w61ReadProgress(t *testing.T, pool *pgxpool.Pool, userID, bookID uuid.UUID) w61ProgressRow {
	t.Helper()
	var r w61ProgressRow
	err := pool.QueryRow(context.Background(), `
		SELECT chapter_index, char_offset, version, chapter_title
		FROM reading_progress
		WHERE user_id = $1 AND book_id = $2`, userID, bookID).
		Scan(&r.ChapterIndex, &r.CharOffset, &r.Version, &r.ChapterTitle)
	if err != nil {
		t.Fatalf("read progress (book=%s): %v", bookID, err)
	}
	return r
}

func w61ReadBookmarks(t *testing.T, pool *pgxpool.Pool, userID, bookID uuid.UUID) []w61BookmarkRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT id, chapter_index, char_offset
		FROM bookmarks
		WHERE user_id = $1 AND book_id = $2
		ORDER BY id ASC`, userID, bookID)
	if err != nil {
		t.Fatalf("read bookmarks: %v", err)
	}
	defer rows.Close()
	var out []w61BookmarkRow
	for rows.Next() {
		var r w61BookmarkRow
		if err := rows.Scan(&r.ID, &r.ChapterIndex, &r.CharOffset); err != nil {
			t.Fatalf("scan bookmark: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate bookmarks: %v", err)
	}
	return out
}

func w61BookSnapshot(t *testing.T, pool *pgxpool.Pool, bookID uuid.UUID) string {
	t.Helper()
	var snap string
	err := pool.QueryRow(context.Background(), `SELECT jsonb_build_object(
		'book', (SELECT to_jsonb(b) FROM books b WHERE id = $1),
		'chapters', (SELECT COALESCE(jsonb_agg(to_jsonb(c) ORDER BY sort_order, id), '[]'::jsonb) FROM chapters c WHERE book_id = $1),
		'overrides', (SELECT COALESCE(jsonb_agg(to_jsonb(o) ORDER BY chapter_index, id), '[]'::jsonb) FROM chapter_source_overrides o WHERE book_id = $1),
		'progress', (SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY id), '[]'::jsonb) FROM reading_progress p WHERE book_id = $1),
		'bookmarks', (SELECT COALESCE(jsonb_agg(to_jsonb(m) ORDER BY id), '[]'::jsonb) FROM bookmarks m WHERE book_id = $1)
	)::text`, bookID).Scan(&snap)
	if err != nil {
		t.Fatalf("snapshot book %s: %v", bookID, err)
	}
	return snap
}

func w61SetProgress(t *testing.T, base, token string, bookID uuid.UUID, chapterIndex, charOffset int, ratio float64) int {
	t.Helper()
	st, raw := doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/progress", token, nil)
	if st != http.StatusOK {
		t.Fatalf("get progress status=%d body=%s", st, raw)
	}
	var cur struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &cur); err != nil {
		t.Fatalf("decode progress: %v: %s", err, raw)
	}
	st, raw = doJSONH(t, http.MethodPut, base+"/books/"+bookID.String()+"/progress", token,
		mustJSON(t, map[string]any{
			"chapter_index": chapterIndex,
			"char_offset":   charOffset,
			"chapter_ratio": ratio,
		}),
		map[string]string{"If-Match": fmt.Sprintf(`"%d"`, cur.Version)})
	if st != http.StatusOK {
		t.Fatalf("put progress status=%d body=%s", st, raw)
	}
	var updated struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatalf("decode updated progress: %v: %s", err, raw)
	}
	return updated.Version
}

func w61CreateBookmark(t *testing.T, base, token string, bookID uuid.UUID, chapterIndex, charOffset int, title string) uuid.UUID {
	t.Helper()
	st, raw := doJSON(t, http.MethodPost, base+"/books/"+bookID.String()+"/bookmarks", token,
		mustJSON(t, map[string]any{
			"chapter_index": chapterIndex,
			"char_offset":   charOffset,
			"chapter_title": title,
		}))
	if st != http.StatusCreated {
		t.Fatalf("create bookmark status=%d body=%s", st, raw)
	}
	var bm struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(raw, &bm); err != nil {
		t.Fatalf("decode bookmark: %v: %s", err, raw)
	}
	return bm.ID
}

func w61SetOverride(t *testing.T, base, token string, bookID, overrideSourceID uuid.UUID, chapterIndex int, chapterURL string) {
	t.Helper()
	st, raw := doJSON(t, http.MethodPost,
		fmt.Sprintf("%s/books/%s/chapters/%d/override", base, bookID.String(), chapterIndex),
		token,
		mustJSON(t, map[string]any{
			"chapter_url": chapterURL,
			"source_id":   overrideSourceID.String(),
		}))
	if st != http.StatusOK {
		t.Fatalf("set override idx=%d status=%d body=%s", chapterIndex, st, raw)
	}
}

func w61RefreshChaptersRaw(t *testing.T, base, token string, bookID uuid.UUID) (int, chapterListResp, []byte) {
	t.Helper()
	st, raw := doJSON(t, http.MethodGet, base+"/books/"+bookID.String()+"/chapters?refresh=true", token, nil)
	var out chapterListResp
	if st == http.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode chapter list: %v: %s", err, raw)
		}
	}
	return st, out, raw
}

func w61SetupBookPair(t *testing.T, initialSlugs []string) (
	site *w61SyntheticSite,
	ts *httptest.Server,
	pool *pgxpool.Pool,
	base string,
	userID uuid.UUID,
	token string,
	s1 uuid.UUID,
	s2 uuid.UUID,
	bookID uuid.UUID,
	tocPath string,
) {
	t.Helper()
	site = newW61SyntheticSite(t)
	tocPath = "/s1/toc"
	site.SetTOC(tocPath, initialSlugs)
	for _, slug := range initialSlugs {
		site.SetContent("/s1/ch/"+slug, "S1_CONTENT_"+slug)
	}
	site.SetContent("/s1/ch/x", "S1_CONTENT_x")
	site.SetContent("/s1/ch/y", "S1_CONTENT_y")
	site.SetContent("/s1/ch/d", "S1_CONTENT_d")
	site.SetContent("/s2/override/c0", "S2_OVERRIDE_CONTENT_c0")
	site.SetContent("/s2/override/c1", "S2_OVERRIDE_CONTENT_c1")
	site.SetContent("/s2/override/c2", "S2_OVERRIDE_CONTENT_c2")
	site.SetContent("/s2/override/c8", "S2_OVERRIDE_CONTENT_c8")
	site.SetContent("/s2/override/c2-reactivated", "S2_OVERRIDE_REACTIVATED_c2")

	ft := newW61LoopbackFetcher(site.srv)
	ts, pool = newTestServer(t, ft)
	base = ts.URL + "/api/v1"
	var username, password string
	userID, username, password = seedUser(t, pool)
	token = login(t, base, username, password)
	rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", "")
	s1 = seedSource(t, pool, userID, site.URL("/s1"), rules)
	s2 = seedSource(t, pool, userID, site.URL("/s2"), rules)
	_, book := createBook(t, base, token, "Wave61_CF0043_Book", s1, site.URL(tocPath))
	bookID = book.ID

	st, list := getChapters(t, base, token, bookID.String(), "")
	if st != http.StatusOK || list.Total != len(initialSlugs) {
		t.Fatalf("initial TOC fetch status=%d total=%d want=%d", st, list.Total, len(initialSlugs))
	}
	return
}

// TestWave61CF0043_StaleOverrideTOCRelocation verifies YL-CF-0043 end-to-end
// through the real HTTP API, loopback httptest synthetic book sources, and real PostgreSQL.
func TestWave61CF0043_StaleOverrideTOCRelocation(t *testing.T) {
	if os.Getenv("YLREADER_REQUIRE_REAL_PG") == "1" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("YLREADER_REQUIRE_REAL_PG=1 requires TEST_DATABASE_URL; refusing SKIP")
	}

	// 1. RED CASE: Direct shrink (3->2, override(2) -> stale) then regrow+prepend ([x,a,b,c]).
	t.Run("red_direct_shrink_then_regrow_prepend_with_stale_override", func(t *testing.T) {
		site, _, pool, base, userID, token, s1, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c"})

		progVer := w61SetProgress(t, base, token, bookID, 0, 17, 0.25)
		bmID := w61CreateBookmark(t, base, token, bookID, 1, 9, "Chapter b")
		w61SetOverride(t, base, token, bookID, s2, 2, site.URL("/s2/override/c2"))
		origOv := w61ReadOverride(t, pool, bookID, 2)
		if origOv.Status != "active" {
			t.Fatalf("initial override status=%q, want active", origOv.Status)
		}
		if cnt := dbInt(t, pool, `SELECT override_count FROM v_bookshelf WHERE id = $1`, bookID); cnt != 1 {
			t.Fatalf("initial v_bookshelf.override_count=%d, want 1", cnt)
		}

		// Shrink 3 -> 2: override(2) becomes stale, original row metadata preserved.
		site.SetTOC(tocPath, []string{"a", "b"})
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)
		if st != http.StatusOK || list.Total != 2 {
			t.Fatalf("shrink refresh status=%d total=%d body=%s", st, list.Total, raw)
		}
		staleOv := w61ReadOverride(t, pool, bookID, 2)
		if staleOv.ID != origOv.ID || staleOv.SourceID != origOv.SourceID || staleOv.ChapterURL != origOv.ChapterURL || staleOv.Status != "stale" {
			t.Fatalf("after shrink override=%+v, want same row with status=stale", staleOv)
		}
		if cnt := dbInt(t, pool, `SELECT override_count FROM v_bookshelf WHERE id = $1`, bookID); cnt != 0 {
			t.Fatalf("after shrink v_bookshelf.override_count=%d, want 0", cnt)
		}
		progBeforeRegrow := w61ReadProgress(t, pool, userID, bookID)
		if progBeforeRegrow.ChapterIndex != 0 || progBeforeRegrow.CharOffset != 17 || progBeforeRegrow.Version < progVer {
			t.Fatalf("unexpected progress after shrink: %+v", progBeforeRegrow)
		}

		// Regrow + prepend directly: [a, b] -> [x, a, b, c].
		targetSlugs := []string{"x", "a", "b", "c"}
		site.SetTOC(tocPath, targetSlugs)
		st, list, raw = w61RefreshChaptersRaw(t, base, token, bookID)

		afterTotal := dbInt(t, pool, `SELECT total_chapters FROM books WHERE id = $1`, bookID)
		afterRows := w61ReadChapters(t, pool, bookID, s1)
		afterOv := w61ReadOverride(t, pool, bookID, 2)
		afterProg := w61ReadProgress(t, pool, userID, bookID)
		afterBms := w61ReadBookmarks(t, pool, userID, bookID)
		t.Logf("direct regrow+prepend: HTTP=%d err_code=%q total_chapters=%d ch_count=%d ov_status=%s prog_idx=%d bm_idx=%d body=%s",
			st, errorCode(t, raw), afterTotal, len(afterRows), afterOv.Status, afterProg.ChapterIndex, afterBms[0].ChapterIndex, string(raw))

		if st != http.StatusOK {
			// Verify failed transaction rolled back atomically before reporting defect reproduction.
			if st != http.StatusUnprocessableEntity || errorCode(t, raw) != "relocation_failed" {
				t.Fatalf("unexpected failure status=%d body=%s", st, raw)
			}
			if afterTotal != 2 || !slices.Equal(w61ChapterURLs(afterRows), w61ExpectedS1URLs(site, []string{"a", "b"})) {
				t.Errorf("rollback integrity broken on 422: total=%d urls=%v", afterTotal, w61ChapterURLs(afterRows))
			}
			if afterOv.Status != "stale" || afterProg.ChapterIndex != 0 || afterBms[0].ChapterIndex != 1 {
				t.Errorf("rollback altered state on 422: ov=%+v prog=%+v bm=%+v", afterOv, afterProg, afterBms[0])
			}
			t.Fatalf("REPRODUCED YL-CF-0043: stale override at idx=2 blocked direct regrow+prepend with HTTP 422 relocation_failed (total_chapters stuck at %d)", afterTotal)
		}

		// Phase B assertions: TOC updated, stale override preserved as stale (NOT reactivated/deleted),
		// progress and bookmark relocated, content at idx=2 falls back to active source S1.
		if list.Total != 4 || afterTotal != 4 {
			t.Fatalf("after regrow+prepend api_total=%d db_total=%d, want 4", list.Total, afterTotal)
		}
		if got, want := w61ChapterURLs(afterRows), w61ExpectedS1URLs(site, targetSlugs); !slices.Equal(got, want) {
			t.Fatalf("persisted chapter URLs=%v, want %v", got, want)
		}
		if afterOv.ID != origOv.ID || afterOv.SourceID != origOv.SourceID || afterOv.ChapterURL != origOv.ChapterURL || afterOv.Status != "stale" {
			t.Fatalf("stale override contract violated: got %+v, want preserved stale row %+v", afterOv, staleOv)
		}
		if cnt := dbInt(t, pool, `SELECT override_count FROM v_bookshelf WHERE id = $1`, bookID); cnt != 0 {
			t.Fatalf("v_bookshelf.override_count=%d, want 0 (stale must not count as active)", cnt)
		}
		if afterProg.ChapterIndex != 1 || afterProg.CharOffset != 17 || afterProg.Version != progBeforeRegrow.Version+1 {
			t.Fatalf("progress relocation mismatch: got %+v, want idx=1 offset=17 ver=%d", afterProg, progBeforeRegrow.Version+1)
		}
		if len(afterBms) != 1 || afterBms[0].ID != bmID || afterBms[0].ChapterIndex != 2 || afterBms[0].CharOffset != 9 {
			t.Fatalf("bookmark relocation mismatch: got %+v, want id=%s idx=2 offset=9", afterBms, bmID)
		}

		// Cached API chapter list exposes override_status=stale on idx=2; GET /content ignores stale and uses S1.
		stCached, cachedList := getChapters(t, base, token, bookID.String(), "")
		if stCached != http.StatusOK || len(cachedList.Items) != 4 {
			t.Fatalf("cached chapters status=%d len=%d", stCached, len(cachedList.Items))
		}
		if active := cachedList.Items[2].IsOverridden; active == nil || *active {
			t.Fatal("stale override must remain clearable but inactive")
		}
		if cachedList.Items[2].OverrideStatus == nil || *cachedList.Items[2].OverrideStatus != "stale" {
			t.Fatalf("cached chapter[2].override_status=%v, want stale", cachedList.Items[2].OverrideStatus)
		}
		stCont, cont := getContent(t, base, token, bookID.String(), "?chapter_index=2")
		if stCont != http.StatusOK || !strings.Contains(cont.Content, "S1_CONTENT_b") {
			t.Fatalf("GET /content idx=2 status=%d content=%q, want active source S1_CONTENT_b (stale override must not route)", stCont, cont.Content)
		}
		if cont.IsOverridden != nil && *cont.IsOverridden {
			t.Fatalf("GET /content idx=2 is_overridden=true on stale override, want false")
		}
	})

	// 2. RED CASE: Two-step shrink (10->5) -> simple regrow (5->10, stays stale) -> prepend (10->11).
	t.Run("red_two_step_shrink_regrow_then_prepend_with_stale_override", func(t *testing.T) {
		slugs10 := []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"}
		site, _, pool, base, userID, token, s1, s2, bookID, tocPath := w61SetupBookPair(t, slugs10)

		w61SetProgress(t, base, token, bookID, 0, 23, 0.1)
		w61SetOverride(t, base, token, bookID, s2, 8, site.URL("/s2/override/c8"))
		origOv := w61ReadOverride(t, pool, bookID, 8)

		// Step 1: Shrink 10 -> 5 -> override(8) becomes stale.
		site.SetTOC(tocPath, slugs10[:5])
		if st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK || list.Total != 5 {
			t.Fatalf("shrink 10->5 failed: status=%d total=%d body=%s", st, list.Total, raw)
		}
		if ov := w61ReadOverride(t, pool, bookID, 8); ov.Status != "stale" {
			t.Fatalf("override(8) after shrink=%q, want stale", ov.Status)
		}

		// Step 2: Regrow 5 -> 10 (append recovery) -> succeeds, override(8) MUST stay stale (no unapproved auto-recovery).
		site.SetTOC(tocPath, slugs10)
		if st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK || list.Total != 10 {
			t.Fatalf("regrow 5->10 failed: status=%d total=%d body=%s", st, list.Total, raw)
		}
		if ov := w61ReadOverride(t, pool, bookID, 8); ov.Status != "stale" || ov.ID != origOv.ID {
			t.Fatalf("override(8) after simple regrow=%+v, want preserved stale", ov)
		}

		// Step 3: Prepend 1 chapter -> 11 chapters [x, c0..c9].
		slugs11 := append([]string{"x"}, slugs10...)
		site.SetTOC(tocPath, slugs11)
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)

		afterTotal := dbInt(t, pool, `SELECT total_chapters FROM books WHERE id = $1`, bookID)
		afterRows := w61ReadChapters(t, pool, bookID, s1)
		afterOv := w61ReadOverride(t, pool, bookID, 8)
		afterProg := w61ReadProgress(t, pool, userID, bookID)
		t.Logf("two-step 10->5->10->11: HTTP=%d err_code=%q total_chapters=%d ov_status=%s prog_idx=%d",
			st, errorCode(t, raw), afterTotal, afterOv.Status, afterProg.ChapterIndex)

		if st != http.StatusOK {
			if st != http.StatusUnprocessableEntity || errorCode(t, raw) != "relocation_failed" {
				t.Fatalf("unexpected failure status=%d body=%s", st, raw)
			}
			if afterTotal != 10 || !slices.Equal(w61ChapterURLs(afterRows), w61ExpectedS1URLs(site, slugs10)) || afterProg.ChapterIndex != 0 {
				t.Errorf("rollback integrity broken on two-step 422: total=%d prog=%+v", afterTotal, afterProg)
			}
			t.Fatalf("REPRODUCED YL-CF-0043 (two-step): stale override(8) blocked 10->11 prepend with HTTP 422 relocation_failed")
		}

		if list.Total != 11 || afterTotal != 11 {
			t.Fatalf("total=%d/%d, want 11", list.Total, afterTotal)
		}
		if got, want := w61ChapterURLs(afterRows), w61ExpectedS1URLs(site, slugs11); !slices.Equal(got, want) {
			t.Fatalf("persisted URLs mismatch: got len=%d", len(got))
		}
		if afterOv.ID != origOv.ID || afterOv.Status != "stale" || afterOv.ChapterURL != origOv.ChapterURL {
			t.Fatalf("override(8) altered: %+v", afterOv)
		}
		if afterProg.ChapterIndex != 1 || afterProg.CharOffset != 23 {
			t.Fatalf("progress mismatch: %+v, want idx=1 offset=23", afterProg)
		}
	})

	// 3. RED CASE: Coexisting active override(2) + stale override(8).
	// Reorder AFTER active idx=2 must succeed (skipping stale idx=8 while keeping active idx=2);
	// a subsequent prepend must move the active override and preserve the stale row.
	t.Run("red_coexisting_in_range_active_and_stale_override_reorder_after_active", func(t *testing.T) {
		slugs10 := []string{"c0", "c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8", "c9"}
		site, _, pool, base, userID, token, s1, s2, bookID, tocPath := w61SetupBookPair(t, slugs10)

		w61SetProgress(t, base, token, bookID, 4, 31, 0.5)
		w61SetOverride(t, base, token, bookID, s2, 2, site.URL("/s2/override/c2"))
		w61SetOverride(t, base, token, bookID, s2, 8, site.URL("/s2/override/c8"))

		// Shrink 10 -> 5: idx=2 MUST remain active, idx=8 MUST become stale.
		site.SetTOC(tocPath, slugs10[:5])
		if st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK || list.Total != 5 {
			t.Fatalf("shrink failed: status=%d total=%d body=%s", st, list.Total, raw)
		}
		if ov2 := w61ReadOverride(t, pool, bookID, 2); ov2.Status != "active" {
			t.Fatalf("in-range override(2) status=%q, want active", ov2.Status)
		}
		if ov8 := w61ReadOverride(t, pool, bookID, 8); ov8.Status != "stale" {
			t.Fatalf("out-of-range override(8) status=%q, want stale", ov8.Status)
		}
		if cnt := dbInt(t, pool, `SELECT override_count FROM v_bookshelf WHERE id = $1`, bookID); cnt != 1 {
			t.Fatalf("v_bookshelf.override_count=%d, want 1", cnt)
		}

		// Regrow & insert 'x' AFTER idx=2: [c0, c1, c2, x, c3, c4, c5, c6, c7, c8, c9].
		// Active idx=2 stays at idx=2 (URL c2 unchanged); stale idx=8 is back in-range.
		afterActiveSlugs := []string{"c0", "c1", "c2", "x", "c3", "c4", "c5", "c6", "c7", "c8", "c9"}
		site.SetTOC(tocPath, afterActiveSlugs)
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)

		afterTotal := dbInt(t, pool, `SELECT total_chapters FROM books WHERE id = $1`, bookID)
		afterRows := w61ReadChapters(t, pool, bookID, s1)
		ov2 := w61ReadOverride(t, pool, bookID, 2)
		ov8 := w61ReadOverride(t, pool, bookID, 8)
		prog := w61ReadProgress(t, pool, userID, bookID)
		t.Logf("coexisting insert-after-active: HTTP=%d err_code=%q total=%d ov2=%s ov8=%s prog_idx=%d",
			st, errorCode(t, raw), afterTotal, ov2.Status, ov8.Status, prog.ChapterIndex)

		if st != http.StatusOK {
			if st != http.StatusUnprocessableEntity || errorCode(t, raw) != "relocation_failed" {
				t.Fatalf("unexpected failure status=%d body=%s", st, raw)
			}
			if afterTotal != 5 || ov2.Status != "active" || ov8.Status != "stale" || prog.ChapterIndex != 4 {
				t.Errorf("rollback broken on coexisting 422: total=%d ov2=%s ov8=%s prog=%+v", afterTotal, ov2.Status, ov8.Status, prog)
			}
			t.Fatalf("REPRODUCED YL-CF-0043 (coexisting): stale override(8) blocked valid reorder after stable active override(2) with HTTP 422")
		}

		if list.Total != 11 || afterTotal != 11 || !slices.Equal(w61ChapterURLs(afterRows), w61ExpectedS1URLs(site, afterActiveSlugs)) {
			t.Fatalf("unexpected chapters after reorder: total=%d", afterTotal)
		}
		if ov2.Status != "active" || ov8.Status != "stale" {
			t.Fatalf("override statuses after reorder: ov2=%s ov8=%s, want active/stale", ov2.Status, ov8.Status)
		}
		if prog.ChapterIndex != 5 || prog.CharOffset != 31 {
			t.Fatalf("progress after insert-after-active: %+v, want idx=5 (c4) offset=31", prog)
		}
		// Active override(2) still routes content to S2.
		stCont, cont := getContent(t, base, token, bookID.String(), "?chapter_index=2")
		if stCont != http.StatusOK || !strings.Contains(cont.Content, "S2_OVERRIDE_CONTENT_c2") {
			t.Fatalf("active override(2) content status=%d content=%q, want S2_OVERRIDE_CONTENT_c2", stCont, cont.Content)
		}

		site.SetTOC(tocPath, append([]string{"y"}, afterActiveSlugs...))
		if st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK || list.Total != 12 {
			t.Fatalf("prepend before active override status=%d body=%s", st, raw)
		}
		moved, stale := w61ReadOverride(t, pool, bookID, 3), w61ReadOverride(t, pool, bookID, 8)
		if moved.ID != ov2.ID || moved.Status != "active" || stale.ID != ov8.ID || stale.Status != "stale" {
			t.Fatalf("active/stale identity after prepend: %+v %+v", moved, stale)
		}
	})

	t.Run("control_active_override_moves_with_prepend", func(t *testing.T) {
		site, _, pool, base, user, token, _, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c"})
		w61SetProgress(t, base, token, bookID, 1, 12, 0.4)
		w61CreateBookmark(t, base, token, bookID, 2, 5, "Chapter c")
		w61SetOverride(t, base, token, bookID, s2, 0, site.URL("/s2/override/c0"))
		before := w61ReadOverride(t, pool, bookID, 0)
		site.SetTOC(tocPath, []string{"x", "a", "b", "c"})
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)
		if st != http.StatusOK || list.Total != 4 {
			t.Fatalf("shifted active override status=%d body=%s", st, raw)
		}
		after := w61ReadOverride(t, pool, bookID, 1)
		prog, marks := w61ReadProgress(t, pool, user, bookID), w61ReadBookmarks(t, pool, user, bookID)
		if after.ID != before.ID || after.Status != "active" || prog.ChapterIndex != 2 || prog.CharOffset != 12 ||
			len(marks) != 1 || marks[0].ChapterIndex != 3 || marks[0].CharOffset != 5 {
			t.Fatalf("inconsistent references: %+v %+v %+v", after, prog, marks)
		}
		for i, want := range []string{"S1_CONTENT_x", "S2_OVERRIDE_CONTENT_c0"} {
			status, content := getContent(t, base, token, bookID.String(), fmt.Sprintf("?chapter_index=%d", i))
			if status != http.StatusOK || !strings.Contains(content.Content, want) {
				t.Fatalf("index %d: %d %+v", i, status, content)
			}
		}
	})

	t.Run("control_missing_target_keeps_inactive_override", func(t *testing.T) {
		site, _, pool, base, _, token, _, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c"})
		w61SetOverride(t, base, token, bookID, s2, 1, site.URL("/s2/override/c1"))
		before := w61ReadOverride(t, pool, bookID, 1)
		site.SetTOC(tocPath, []string{"a", "d", "c"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK {
			t.Fatalf("missing target status=%d body=%s", st, raw)
		}
		if after := w61ReadOverride(t, pool, bookID, 1); after.ID != before.ID || after.Status != "stale" || after.ChapterURL != before.ChapterURL {
			t.Fatalf("missing target override: %+v", after)
		}
		if st, c := getContent(t, base, token, bookID.String(), "?chapter_index=1"); st != http.StatusOK || !strings.Contains(c.Content, "S1_CONTENT_d") {
			t.Fatalf("stale override routed content: %d %+v", st, c)
		}
	})

	// 6. POSITIVE CONTROL: Active override at stable index allows reorder of later chapters and routes content to S2.
	t.Run("control_active_override_stable_index_allows_reorder_after_it", func(t *testing.T) {
		site, _, pool, base, userID, token, s1, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c", "d"})
		w61SetProgress(t, base, token, bookID, 2, 19, 0.3)
		w61SetOverride(t, base, token, bookID, s2, 0, site.URL("/s2/override/c0"))

		wantSlugs := []string{"a", "x", "b", "c", "d"}
		site.SetTOC(tocPath, wantSlugs)
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)
		if st != http.StatusOK || list.Total != 5 {
			t.Fatalf("stable active override refresh status=%d total=%d body=%s", st, list.Total, raw)
		}
		if got := w61ChapterURLs(w61ReadChapters(t, pool, bookID, s1)); !slices.Equal(got, w61ExpectedS1URLs(site, wantSlugs)) {
			t.Fatalf("chapter URLs=%v, want %v", got, w61ExpectedS1URLs(site, wantSlugs))
		}
		if ov := w61ReadOverride(t, pool, bookID, 0); ov.Status != "active" {
			t.Fatalf("override(0) status=%q, want active", ov.Status)
		}
		if prog := w61ReadProgress(t, pool, userID, bookID); prog.ChapterIndex != 3 || prog.CharOffset != 19 {
			t.Fatalf("progress=%+v, want idx=3 (c) offset=19", prog)
		}
		stCont, cont := getContent(t, base, token, bookID.String(), "?chapter_index=0")
		if stCont != http.StatusOK || !strings.Contains(cont.Content, "S2_OVERRIDE_CONTENT_c0") {
			t.Fatalf("active override(0) content status=%d content=%q", stCont, cont.Content)
		}
	})

	// 7. POSITIVE CONTROL: Manually deleting the stale override restores refresh even before fix (causal proof).
	t.Run("control_manual_delete_stale_override_restores_refresh", func(t *testing.T) {
		site, _, pool, base, _, token, s1, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c"})
		w61SetOverride(t, base, token, bookID, s2, 2, site.URL("/s2/override/c2"))

		site.SetTOC(tocPath, []string{"a", "b"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK {
			t.Fatalf("shrink failed: status=%d body=%s", st, raw)
		}
		if ov := w61ReadOverride(t, pool, bookID, 2); ov.Status != "stale" {
			t.Fatalf("override(2) status=%q, want stale", ov.Status)
		}

		stDel, rawDel := doJSON(t, http.MethodDelete, base+"/books/"+bookID.String()+"/chapters/2/override", token, nil)
		if stDel != http.StatusNoContent {
			t.Fatalf("delete stale override status=%d body=%s", stDel, rawDel)
		}
		wantSlugs := []string{"x", "a", "b", "c"}
		site.SetTOC(tocPath, wantSlugs)
		st, list, raw := w61RefreshChaptersRaw(t, base, token, bookID)
		if st != http.StatusOK || list.Total != 4 {
			t.Fatalf("refresh after manual delete status=%d total=%d body=%s", st, list.Total, raw)
		}
		if got := w61ChapterURLs(w61ReadChapters(t, pool, bookID, s1)); !slices.Equal(got, w61ExpectedS1URLs(site, wantSlugs)) {
			t.Fatalf("persisted URLs=%v", got)
		}
	})

	// 8. POSITIVE CONTROL: Explicit user reactivation via POST .../override turns stale back to active,
	// allowing it to follow a subsequent chapter move.
	t.Run("control_explicit_reactivation_restores_active_protection", func(t *testing.T) {
		site, _, pool, base, _, token, _, s2, bookID, tocPath := w61SetupBookPair(t, []string{"a", "b", "c"})
		w61SetOverride(t, base, token, bookID, s2, 2, site.URL("/s2/override/c2"))

		site.SetTOC(tocPath, []string{"a", "b"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK {
			t.Fatalf("shrink failed: status=%d body=%s", st, raw)
		}
		site.SetTOC(tocPath, []string{"a", "b", "c"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token, bookID); st != http.StatusOK {
			t.Fatalf("regrow failed: status=%d body=%s", st, raw)
		}
		if ov := w61ReadOverride(t, pool, bookID, 2); ov.Status != "stale" {
			t.Fatalf("override(2) after regrow=%q, want stale", ov.Status)
		}

		// Explicit user re-set restores status='active'.
		w61SetOverride(t, base, token, bookID, s2, 2, site.URL("/s2/override/c2-reactivated"))
		if ov := w61ReadOverride(t, pool, bookID, 2); ov.Status != "active" {
			t.Fatalf("override(2) after explicit re-set=%q, want active", ov.Status)
		}

		site.SetTOC(tocPath, []string{"x", "a", "b", "c"})
		st, _, raw := w61RefreshChaptersRaw(t, base, token, bookID)
		if st != http.StatusOK {
			t.Fatalf("prepend after explicit reactivation status=%d body=%s", st, raw)
		}
		if ov := w61ReadOverride(t, pool, bookID, 3); ov.Status != "active" || ov.ChapterURL != site.URL("/s2/override/c2-reactivated") {
			t.Fatalf("reactivated override did not move: %+v", ov)
		}
	})

	// 9. POSITIVE CONTROL: Same-user second book and second-user book remain 100% isolated.
	t.Run("control_multi_book_and_multi_tenant_isolation", func(t *testing.T) {
		site, _, pool, base, _, token1, s1User1, s2User1, bookA, tocPathA := w61SetupBookPair(t, []string{"a", "b", "c"})
		rules := contentRulesJSON("ul.list li", "a@text", "a@href", "", "", "div#content@text", "")

		// Same user (User 1), Book B with its own active override and progress.
		tocPathB := "/s1/toc-b"
		site.SetTOC(tocPathB, []string{"a", "b", "c"})
		_, bookB := createBook(t, base, token1, "Wave61_SameUser_OtherBook", s1User1, site.URL(tocPathB))
		if st, list := getChapters(t, base, token1, bookB.ID.String(), ""); st != http.StatusOK || list.Total != 3 {
			t.Fatalf("bookB initial TOC status=%d total=%d", st, list.Total)
		}
		w61SetProgress(t, base, token1, bookB.ID, 1, 44, 0.5)
		w61SetOverride(t, base, token1, bookB.ID, s2User1, 2, site.URL("/s2/override/c2"))

		// Second user (User 2), Book C with both active and stale overrides.
		user2ID, u2Name, u2Pass := seedUser(t, pool)
		token2 := login(t, base, u2Name, u2Pass)
		s1User2 := seedSource(t, pool, user2ID, site.URL("/s1"), rules)
		s2User2 := seedSource(t, pool, user2ID, site.URL("/s2"), rules)
		tocPathC := "/s1/toc-c"
		site.SetTOC(tocPathC, []string{"a", "b", "c"})
		_, bookC := createBook(t, base, token2, "Wave61_OtherTenant_Book", s1User2, site.URL(tocPathC))
		if st, list := getChapters(t, base, token2, bookC.ID.String(), ""); st != http.StatusOK || list.Total != 3 {
			t.Fatalf("bookC initial TOC status=%d total=%d", st, list.Total)
		}
		w61SetOverride(t, base, token2, bookC.ID, s2User2, 0, site.URL("/s2/override/c0"))
		w61SetOverride(t, base, token2, bookC.ID, s2User2, 2, site.URL("/s2/override/c2"))
		site.SetTOC(tocPathC, []string{"a", "b"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token2, bookC.ID); st != http.StatusOK {
			t.Fatalf("bookC shrink status=%d body=%s", st, raw)
		}

		snapBBefore := w61BookSnapshot(t, pool, bookB.ID)
		snapCBefore := w61BookSnapshot(t, pool, bookC.ID)

		// Exercise Book A: active override + shrink + active-shift + successful refresh.
		w61SetOverride(t, base, token1, bookA, s2User1, 0, site.URL("/s2/override/c0"))
		w61SetOverride(t, base, token1, bookA, s2User1, 2, site.URL("/s2/override/c2"))
		site.SetTOC(tocPathA, []string{"a", "b"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token1, bookA); st != http.StatusOK {
			t.Fatalf("bookA shrink status=%d body=%s", st, raw)
		}
		site.SetTOC(tocPathA, []string{"x", "a", "b"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token1, bookA); st != http.StatusOK {
			t.Fatalf("bookA active-shift expected 200, got %d body=%s", st, raw)
		}
		site.SetTOC(tocPathA, []string{"a", "b", "c"})
		if st, _, raw := w61RefreshChaptersRaw(t, base, token1, bookA); st != http.StatusOK {
			t.Fatalf("bookA regrow status=%d body=%s", st, raw)
		}

		if snapBAfter := w61BookSnapshot(t, pool, bookB.ID); snapBAfter != snapBBefore {
			t.Fatalf("same-user Book B was mutated by Book A TOC operations")
		}
		if snapCAfter := w61BookSnapshot(t, pool, bookC.ID); snapCAfter != snapCBefore {
			t.Fatalf("other-tenant Book C was mutated by Book A TOC operations")
		}
	})
}
