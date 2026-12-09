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
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

// w56LoopbackFetcher forwards synthetic book source requests exclusively to a
// test-owned loopback httptest.Server while preserving real HTTP redirects and
// FinalURL semantics without altering production Fetcher SSRF policy.
type w56LoopbackFetcher struct {
	allowedHost string
	client      *http.Client
	mu          sync.Mutex
	calls       []string
}

func newW56LoopbackFetcher(ts *httptest.Server) *w56LoopbackFetcher {
	u, err := url.Parse(ts.URL)
	if err != nil {
		panic(err)
	}
	return &w56LoopbackFetcher{
		allowedHost: u.Host,
		client:      ts.Client(),
	}
}

func (f *w56LoopbackFetcher) Get(ctx context.Context, rawURL string, h http.Header) (*fetcher.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host != f.allowedHost {
		return nil, fmt.Errorf("w56 loopback fetcher rejected non-synthetic target %q", rawURL)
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

func (f *w56LoopbackFetcher) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type w56ChapterItem struct {
	ChapterIndex *int    `json:"chapter_index"`
	IsVolume     bool    `json:"is_volume"`
	IsVip        *bool   `json:"is_vip"`
	PublishedAt  *string `json:"published_at"`
	SortOrder    int     `json:"sort_order"`
	Title        string  `json:"title"`
	Url          string  `json:"url"`
}

type w56ChapterListResp struct {
	BookID   uuid.UUID        `json:"book_id"`
	Items    []w56ChapterItem `json:"items"`
	SourceID uuid.UUID        `json:"source_id"`
	Total    int              `json:"total"`
}

func w56GetChapters(t *testing.T, base, token, bookID, query string) (int, w56ChapterListResp, []byte) {
	t.Helper()
	status, raw := doJSON(t, http.MethodGet, base+"/books/"+bookID+"/chapters"+query, token, nil)
	var out w56ChapterListResp
	if status == http.StatusOK {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode w56 chapter list: %v: %s", err, raw)
		}
	}
	return status, out, raw
}

func w56TOCRulesJSON(list, name, chURL, isVol, isVip, updateTime, next string) string {
	rules := map[string]any{
		"toc": map[string]any{
			"chapterList": list,
			"chapterName": name,
			"chapterUrl":  chURL,
			"isVolume":    isVol,
			"isVip":       isVip,
			"updateTime":  updateTime,
			"nextTocUrl":  next,
		},
	}
	b, _ := json.Marshal(rules)
	return string(b)
}

type w56DBChapterRow struct {
	SortOrder    int
	ChapterIndex *int
	Title        string
	URL          string
	IsVolume     bool
	IsVIP        bool
	PublishedAt  *time.Time
}

func w56QueryDBChapters(t *testing.T, pool *pgxpool.Pool, bookID, sourceID uuid.UUID) []w56DBChapterRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT sort_order, chapter_index, title, url, is_volume, is_vip, published_at
		FROM chapters
		WHERE book_id = $1 AND source_id = $2
		ORDER BY sort_order ASC`, bookID, sourceID)
	if err != nil {
		t.Fatalf("query db chapters: %v", err)
	}
	defer rows.Close()
	var out []w56DBChapterRow
	for rows.Next() {
		var r w56DBChapterRow
		var idx *int32
		if err := rows.Scan(&r.SortOrder, &idx, &r.Title, &r.URL, &r.IsVolume, &r.IsVIP, &r.PublishedAt); err != nil {
			t.Fatalf("scan db chapter: %v", err)
		}
		if idx != nil {
			v := int(*idx)
			r.ChapterIndex = &v
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate db chapters: %v", err)
	}
	return out
}

// TestWave56CF0067_TOCSinglePageMultipleNodesBaseUrl verifies that after per-node
// engine.ResetVars(), every chapter node on a single TOC page reads the current page
// baseUrl in chapterName, chapterUrl, and auxiliary fields (isVolume, isVip, updateTime).
func TestWave56CF0067_TOCSinglePageMultipleNodesBaseUrl(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/book/toc-single.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="toc">
			<li><span class="vol">1</span><span class="vip">0</span><span class="ts"></span><a>Volume One</a></li>
			<li><span class="vol">0</span><span class="vip">0</span><span class="ts">2026-05-01 08:00:00</span><a data-id="101">Chapter One</a></li>
			<li><span class="vol">0</span><span class="vip">1</span><span class="ts">2026-05-02 09:30:00</span><a data-id="102">Chapter Two</a></li>
			<li><span class="vol">0</span><span class="vip">0</span><span class="ts">2026-05-03 10:15:00</span><a data-id="103">Chapter Three</a></li>
		</ul></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	tocURL := srcSrv.URL + "/book/toc-single.html"
	rules := w56TOCRulesJSON(
		"ul.toc li",
		`@put:{rawTitle:a@text}@get:{rawTitle}|@get:{baseUrl}`,
		`a@data-id`+"\n"+`@js:result ? ("/read/" + result + "?from=" + encodeURIComponent(baseUrl)) : ""`,
		`span.vol@text`+"\n"+`@js:(result === "1" && baseUrl.indexOf("/book/toc-single.html") >= 0) ? "true" : "false"`,
		`span.vip@text`+"\n"+`@js:(result === "1" && baseUrl.indexOf("/book/toc-single.html") >= 0) ? "true" : "false"`,
		`span.ts@text`+"\n"+`@js:(result && baseUrl.indexOf("/book/toc-single.html") >= 0) ? result : ""`,
		"",
	)
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	_, book := createBook(t, base, token, "Wave56 TOC Single Page BaseUrl", srcID, tocURL)

	status, list, raw := w56GetChapters(t, base, token, book.ID.String(), "")
	if status != http.StatusOK {
		t.Fatalf("GET /chapters status=%d want 200: %s", status, raw)
	}
	if list.Total != 3 || len(list.Items) != 4 {
		t.Fatalf("total=%d len=%d want 3/4", list.Total, len(list.Items))
	}

	encBase := url.QueryEscape(tocURL)
	wantTitles := []string{
		"Volume One|" + tocURL,
		"Chapter One|" + tocURL,
		"Chapter Two|" + tocURL,
		"Chapter Three|" + tocURL,
	}
	wantURLs := []string{
		tocURL,
		srcSrv.URL + "/read/101?from=" + encBase,
		srcSrv.URL + "/read/102?from=" + encBase,
		srcSrv.URL + "/read/103?from=" + encBase,
	}

	if !list.Items[0].IsVolume || list.Items[0].ChapterIndex != nil {
		t.Fatalf("row 0 volume=%v chapter_index=%v want true/nil", list.Items[0].IsVolume, list.Items[0].ChapterIndex)
	}
	if list.Items[0].Title != wantTitles[0] {
		t.Fatalf("row 0 title=%q want %q", list.Items[0].Title, wantTitles[0])
	}
	for i := 1; i < 4; i++ {
		it := list.Items[i]
		if it.IsVolume || it.ChapterIndex == nil || *it.ChapterIndex != i-1 {
			t.Fatalf("row %d volume=%v index=%v want false/%d", i, it.IsVolume, it.ChapterIndex, i-1)
		}
		if it.Title != wantTitles[i] || it.Url != wantURLs[i] {
			t.Fatalf("row %d got (%q, %q) want (%q, %q)", i, it.Title, it.Url, wantTitles[i], wantURLs[i])
		}
		if it.PublishedAt == nil || *it.PublishedAt == "" {
			t.Fatalf("row %d published_at missing (updateTime rule failed to read baseUrl)", i)
		}
	}
	if list.Items[2].IsVip == nil || !*list.Items[2].IsVip {
		t.Fatalf("row 2 is_vip=%v want true", list.Items[2].IsVip)
	}
	if list.Items[1].IsVip != nil && *list.Items[1].IsVip {
		t.Fatalf("row 1 is_vip=%v want false/nil", list.Items[1].IsVip)
	}

	// Independent PostgreSQL readback of persisted chapter rows.
	dbRows := w56QueryDBChapters(t, pool, book.ID, srcID)
	if len(dbRows) != 4 {
		t.Fatalf("db chapter rows=%d want 4", len(dbRows))
	}
	if !dbRows[0].IsVolume || dbRows[0].Title != wantTitles[0] {
		t.Fatalf("db row 0 = %+v want volume title %q", dbRows[0], wantTitles[0])
	}
	for i := 1; i < 4; i++ {
		if dbRows[i].Title != wantTitles[i] || dbRows[i].URL != wantURLs[i] || dbRows[i].PublishedAt == nil {
			t.Fatalf("db row %d = %+v want title=%q url=%q published_at!=nil", i, dbRows[i], wantTitles[i], wantURLs[i])
		}
	}
	if !dbRows[2].IsVIP || dbRows[1].IsVIP || dbRows[3].IsVIP {
		t.Fatalf("db vip flags = [%v,%v,%v] want [false,true,false]", dbRows[1].IsVIP, dbRows[2].IsVIP, dbRows[3].IsVIP)
	}
}

// TestWave56CF0067_TOCMultiPageRedirectAndNextTocURLBaseUrl verifies per-page baseUrl
// updates across 3 TOC pages, HTTP 302 redirect FinalURL propagation on page 1, and
// nextTocUrl rule evaluation reading the current page baseUrl.
func TestWave56CF0067_TOCMultiPageRedirectAndNextTocURLBaseUrl(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/toc/entry", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v1/toc/p1.html", http.StatusFound)
	})
	mux.HandleFunc("/v1/toc/p1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="toc">
			<li><a data-id="1">P1 Ch1</a></li>
			<li><a data-id="2">P1 Ch2</a></li>
		</ul><span class="next" data-file="p2.html">Next</span></body></html>`)
	})
	mux.HandleFunc("/v1/toc/p2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="toc">
			<li><a data-id="3">P2 Ch3</a></li>
			<li><a data-id="4">P2 Ch4</a></li>
		</ul><span class="next" data-file="p3.html">Next</span></body></html>`)
	})
	mux.HandleFunc("/v1/toc/p3.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="toc">
			<li><a data-id="5">P3 Ch5</a></li>
			<li><a data-id="6">P3 Ch6</a></li>
		</ul></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServerOpt(t, ft, func(deps *api.Deps) {
		deps.TOC = deps.TOC.WithSleep(func(context.Context, time.Duration) error { return nil })
	})
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	entryURL := srcSrv.URL + "/v1/toc/entry"
	p1Final := srcSrv.URL + "/v1/toc/p1.html"
	p2Final := srcSrv.URL + "/v1/toc/p2.html"
	p3Final := srcSrv.URL + "/v1/toc/p3.html"

	rules := w56TOCRulesJSON(
		"ul.toc li",
		`a@text`+"\n"+`@js:result + " [" + baseUrl.split("/").pop() + "]"`,
		`a@data-id`+"\n"+`@js:"/ch/" + result + "?pageBase=" + encodeURIComponent(baseUrl)`,
		"", "", "",
		`span.next@data-file`+"\n"+`@js:result ? baseUrl.replace(/[^/]+$/, result) : ""`,
	)
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	_, book := createBook(t, base, token, "Wave56 TOC Multi-Page Redirect BaseUrl", srcID, entryURL)

	status, list, raw := w56GetChapters(t, base, token, book.ID.String(), "")
	if status != http.StatusOK {
		t.Fatalf("GET /chapters status=%d want 200: %s", status, raw)
	}
	if list.Total != 6 || len(list.Items) != 6 {
		t.Fatalf("total=%d len=%d want 6/6", list.Total, len(list.Items))
	}

	pageBases := []string{p1Final, p1Final, p2Final, p2Final, p3Final, p3Final}
	pageFiles := []string{"p1.html", "p1.html", "p2.html", "p2.html", "p3.html", "p3.html"}
	baseNames := []string{"P1 Ch1", "P1 Ch2", "P2 Ch3", "P2 Ch4", "P3 Ch5", "P3 Ch6"}
	for i := 0; i < 6; i++ {
		wantTitle := fmt.Sprintf("%s [%s]", baseNames[i], pageFiles[i])
		wantURL := fmt.Sprintf("%s/ch/%d?pageBase=%s", srcSrv.URL, i+1, url.QueryEscape(pageBases[i]))
		if list.Items[i].SortOrder != i || list.Items[i].ChapterIndex == nil || *list.Items[i].ChapterIndex != i {
			t.Fatalf("item %d order/index mismatch: %+v", i, list.Items[i])
		}
		if list.Items[i].Title != wantTitle || list.Items[i].Url != wantURL {
			t.Fatalf("item %d got (%q, %q) want (%q, %q)", i, list.Items[i].Title, list.Items[i].Url, wantTitle, wantURL)
		}
	}

	wantCalls := []string{entryURL, p2Final, p3Final}
	if got := ft.Calls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("HTTP fetch sequence = %v, want %v", got, wantCalls)
	}

	dbRows := w56QueryDBChapters(t, pool, book.ID, srcID)
	if len(dbRows) != 6 {
		t.Fatalf("db rows=%d want 6", len(dbRows))
	}
	for i := 0; i < 6; i++ {
		wantTitle := fmt.Sprintf("%s [%s]", baseNames[i], pageFiles[i])
		wantURL := fmt.Sprintf("%s/ch/%d?pageBase=%s", srcSrv.URL, i+1, url.QueryEscape(pageBases[i]))
		if dbRows[i].Title != wantTitle || dbRows[i].URL != wantURL {
			t.Fatalf("db row %d got (%q, %q) want (%q, %q)", i, dbRows[i].Title, dbRows[i].URL, wantTitle, wantURL)
		}
	}
}

// TestWave56CF0067_TOCEmptyFinalURLFallbackBaseUrl verifies the fallback contract
// (base = pageURL when resp.FinalURL is empty) with {{baseUrl}} and @get:{baseUrl}.
func TestWave56CF0067_TOCEmptyFinalURLFallbackBaseUrl(t *testing.T) {
	const pageURL = "https://fallback-toc.example.com/dir/index.html"
	ft := mockFetcher{fn: func(_ context.Context, u string, _ http.Header) (*fetcher.Response, error) {
		if u != pageURL {
			return nil, fmt.Errorf("unexpected url %q", u)
		}
		return &fetcher.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body: []byte(`<html><body><ul class="toc">
				<li><a data-slug="alpha">Alpha</a></li>
				<li><a data-slug="beta">Beta</a></li>
			</ul></body></html>`),
			FinalURL: "", // Explicitly empty to exercise existing fallback contract.
		}, nil
	}}
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	rules := w56TOCRulesJSON(
		"ul.toc li",
		`@put:{t:a@text}@get:{t}@{{baseUrl}}`,
		`a@data-slug`+"\n"+`@js:"/fallback/" + result + "?b=" + encodeURIComponent(baseUrl)`,
		"", "", "", "",
	)
	srcID := seedSource(t, pool, userID, "https://fallback-toc.example.com", rules)
	_, book := createBook(t, base, token, "Wave56 TOC Empty FinalURL Fallback", srcID, pageURL)

	status, list, raw := w56GetChapters(t, base, token, book.ID.String(), "")
	if status != http.StatusOK {
		t.Fatalf("GET /chapters status=%d want 200: %s", status, raw)
	}
	if list.Total != 2 || len(list.Items) != 2 {
		t.Fatalf("total=%d len=%d want 2/2", list.Total, len(list.Items))
	}
	enc := url.QueryEscape(pageURL)
	want := []struct{ title, u string }{
		{"Alpha@" + pageURL, "https://fallback-toc.example.com/fallback/alpha?b=" + enc},
		{"Beta@" + pageURL, "https://fallback-toc.example.com/fallback/beta?b=" + enc},
	}
	for i, w := range want {
		if list.Items[i].Title != w.title || list.Items[i].Url != w.u {
			t.Fatalf("item %d got (%q, %q) want (%q, %q)", i, list.Items[i].Title, list.Items[i].Url, w.title, w.u)
		}
	}
}

// TestWave56CF0067_TOCNodeVarIsolationAndIntraNodePutPreserved verifies that
// restoring baseUrl after engine.ResetVars() preserves strict cross-node variable
// isolation while keeping intra-node @put/@get sharing intact.
func TestWave56CF0067_TOCNodeVarIsolationAndIntraNodePutPreserved(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/iso/toc.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="toc">
			<li><a href="/c/1">Node1</a><span class="marker">M1</span></li>
			<li><a href="/c/2">Node2</a><span class="marker">M2</span></li>
		</ul></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServer(t, ft)
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	tocURL := srcSrv.URL + "/iso/toc.html"
	// chapterName runs BEFORE chapterUrl on each node:
	// - chapterName checks that prevNodeMarker from the prior node was cleared by ResetVars().
	// - chapterUrl sets @put:{prevNodeMarker:span.marker@text} and reads baseUrl.
	// - isVip runs AFTER chapterUrl on the SAME node and reads both prevNodeMarker and baseUrl.
	rules := w56TOCRulesJSON(
		"ul.toc li",
		`a@text`+"\n"+`@js:result + "|prev=" + (typeof prevNodeMarker === "string" ? prevNodeMarker : "CLEAN") + "|base=" + baseUrl`,
		`@put:{prevNodeMarker:span.marker@text}a@href`+"\n"+`@js:result + "?m=" + prevNodeMarker + "&b=" + encodeURIComponent(baseUrl)`,
		"",
		`@js:(prevNodeMarker === "M1" && baseUrl.indexOf("/iso/toc.html") >= 0) ? "true" : "false"`,
		"", "",
	)
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	_, book := createBook(t, base, token, "Wave56 TOC Node Isolation", srcID, tocURL)

	status, list, raw := w56GetChapters(t, base, token, book.ID.String(), "")
	if status != http.StatusOK {
		t.Fatalf("GET /chapters status=%d want 200: %s", status, raw)
	}
	if len(list.Items) != 2 {
		t.Fatalf("len=%d want 2", len(list.Items))
	}
	enc := url.QueryEscape(tocURL)
	if list.Items[0].Title != "Node1|prev=CLEAN|base="+tocURL || list.Items[0].Url != srcSrv.URL+"/c/1?m=M1&b="+enc {
		t.Fatalf("node 0 mismatch: %+v", list.Items[0])
	}
	if list.Items[1].Title != "Node2|prev=CLEAN|base="+tocURL || list.Items[1].Url != srcSrv.URL+"/c/2?m=M2&b="+enc {
		t.Fatalf("node 1 mismatch (leaked var or missing baseUrl): %+v", list.Items[1])
	}
	if list.Items[0].IsVip == nil || !*list.Items[0].IsVip {
		t.Fatalf("node 0 is_vip=%v want true (intra-node @put + baseUrl)", list.Items[0].IsVip)
	}
	if list.Items[1].IsVip != nil && *list.Items[1].IsVip {
		t.Fatalf("node 1 is_vip=%v want false/nil", list.Items[1].IsVip)
	}
}

// TestWave56CF0067_TOCNormalSourceAndDedupNoRegression is a positive control verifying
// that standard CSS TOC rules without baseUrl, relative URL resolution, CF-0069
// exact-duplicate deduplication, and multi-page ordering remain completely unaffected.
func TestWave56CF0067_TOCNormalSourceAndDedupNoRegression(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/norm/book/p1.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list">
			<li><a href="c1.html">Ch 1</a></li>
			<li><a href="c1.html">Ch 1</a></li>
			<li><a href="c2.html">Ch 2</a></li>
		</ul><a class="next" href="p2.html">Next</a></body></html>`)
	})
	mux.HandleFunc("/norm/book/p2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<html><body><ul class="list">
			<li><a href="c2.html">Ch 2</a></li>
			<li><a href="c3.html">Ch 3</a></li>
		</ul></body></html>`)
	})
	srcSrv := httptest.NewServer(mux)
	defer srcSrv.Close()

	ft := newW56LoopbackFetcher(srcSrv)
	ts, pool := newTestServerOpt(t, ft, func(deps *api.Deps) {
		deps.TOC = deps.TOC.WithSleep(func(context.Context, time.Duration) error { return nil })
	})
	base := ts.URL + "/api/v1"
	userID, username, password := seedUser(t, pool)
	token := login(t, base, username, password)

	p1URL := srcSrv.URL + "/norm/book/p1.html"
	rules := tocRulesJSON("ul.list li", "a@text", "a@href", "", "a.next@href")
	srcID := seedSource(t, pool, userID, srcSrv.URL, rules)
	_, book := createBook(t, base, token, "Wave56 TOC Normal Dedup Control", srcID, p1URL)

	status, list, raw := w56GetChapters(t, base, token, book.ID.String(), "")
	if status != http.StatusOK {
		t.Fatalf("GET /chapters status=%d want 200: %s", status, raw)
	}
	if list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("total=%d len=%d want 3/3 after CF-0069 dedup", list.Total, len(list.Items))
	}
	for i := 0; i < 3; i++ {
		wantTitle := fmt.Sprintf("Ch %d", i+1)
		wantURL := fmt.Sprintf("%s/norm/book/c%d.html", srcSrv.URL, i+1)
		if list.Items[i].ChapterIndex == nil || *list.Items[i].ChapterIndex != i || list.Items[i].SortOrder != i {
			t.Fatalf("item %d index/order mismatch: %+v", i, list.Items[i])
		}
		if list.Items[i].Title != wantTitle || list.Items[i].Url != wantURL {
			t.Fatalf("item %d got (%q, %q) want (%q, %q)", i, list.Items[i].Title, list.Items[i].Url, wantTitle, wantURL)
		}
	}
}
