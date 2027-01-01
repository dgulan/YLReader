//go:build integration

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

func wave29SHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func wave29SizedText(head, mid, tail string, totalRunes int) string {
	rem := totalRunes - len([]rune(head)) - len([]rune(mid)) - len([]rune(tail))
	if rem < 0 {
		panic("totalRunes too small")
	}
	left := rem / 2
	right := rem - left
	return head + strings.Repeat("文", left) + mid + strings.Repeat("字", right) + tail
}

// wave29NewHandler builds the real API router in-process (no TCP listener) against the isolated PG pool and exclusive LocalFS root.
func wave29NewHandler(t *testing.T, mutate func(pool *pgxpool.Pool, deps *api.Deps)) (http.Handler, *pgxpool.Pool, string) {
	t.Helper()
	pool := testutil.TestPool(t)
	ft := fetcher.New(fetcher.Config{})
	sb := sandbox.New(sandbox.Config{ScriptTimeout: 400 * time.Millisecond}, nil)
	root := t.TempDir()
	store, err := storage.NewLocalFS(root)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	content := service.NewContentService(pool, ft, sb, cache.NewMemory(), store, logger)
	wp := service.NewWorkerPool(pool, 2, logger)
	deps := api.Deps{
		Sources:      service.NewSourceService(pool).WithFetcher(ft),
		Debug:        service.NewDebugService(pool, ft, sb),
		Search:       service.NewSearchService(pool, ft, sb),
		Books:        service.NewBookService(pool, store, logger),
		Progress:     service.NewProgressService(pool),
		Mapping:      service.NewMappingService(pool),
		Overrides:    service.NewOverrideService(pool).WithContent(content),
		TOC:          service.NewTOCService(pool, ft, sb),
		Content:      content,
		Import:       service.NewImportService(pool, store, logger),
		Settings:     service.NewSettingsService(pool, logger),
		Bookmarks:    service.NewBookmarkService(pool, logger),
		ReplaceRules: service.NewReplaceRuleService(pool, logger),
		Storage:      store,
		DBPing:       func(ctx context.Context) error { return pool.Ping(ctx) },
		Log:          logger,
		Jobs:         service.NewJobService(pool, content, wp, logger),
	}
	wp.SetExecuteFunc(deps.Jobs.ExecuteJob)
	if mutate != nil {
		mutate(pool, &deps)
	}
	sessions, err := service.NewBrowserSessions(pool, service.DefaultBrowserPersistenceDays)
	if err != nil {
		t.Fatalf("init browser sessions: %v", err)
	}
	auth, err := api.NewBrowserAuth(sessions, "https://wave29.fixture.invalid")
	if err != nil {
		t.Fatalf("init browser auth: %v", err)
	}
	return api.NewServer(deps).BrowserHandler(auth), pool, root
}

type wave29Recorder struct {
	*httptest.ResponseRecorder
}

func (r *wave29Recorder) SetReadDeadline(time.Time) error { return nil }

func wave29Do(ctx context.Context, h http.Handler, method, target, token, contentType string, body []byte) (int, []byte) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r).WithContext(ctx)
	req.Host = "wave29.fixture.invalid"
	req.TLS = &tls.ConnectionState{}
	req.Header.Set("Origin", "https://wave29.fixture.invalid")
	req.Header.Set("X-YLReader-CSRF", "1")
	applyTestAuth(req, token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := &wave29Recorder{httptest.NewRecorder()}
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func wave29Login(t *testing.T, h http.Handler, username, password string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		bytes.NewReader(mustJSON(t, map[string]string{"username": username, "password": password}))).WithContext(t.Context())
	req.Host = "wave29.fixture.invalid"
	req.TLS = &tls.ConnectionState{}
	req.Header.Set("Origin", "https://wave29.fixture.invalid")
	req.Header.Set("X-YLReader-CSRF", "1")
	req.Header.Set("Content-Type", "application/json")
	rec := &wave29Recorder{httptest.NewRecorder()}
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed HTTP=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("decode login: %v", err)
	}
	var secret string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "__Host-ylreader_sid" {
			secret = c.Value
			break
		}
	}
	if secret == "" {
		t.Fatal("missing v2 session cookie")
	}
	return strings.Join([]string{"https://wave29.fixture.invalid", out.ID, rec.Header().Get("X-YLReader-Session"), secret}, "|")
}

func wave29ImportReq(ctx context.Context, h http.Handler, token, filename, title string, data []byte) (int, []byte) {
	q := url.Values{"filename": {filename}}
	if title != "" {
		q.Set("title", title)
	}
	return wave29Do(ctx, h, http.MethodPost, "/api/v1/books/import?"+q.Encode(), token, "application/octet-stream", data)
}

func wave29RelFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWave29CF0066ImportVolumeOnlyHTTPPG(t *testing.T) {
	t.Run("short_volumes", func(t *testing.T) {
		h, db, root := wave29NewHandler(t, nil)
		uid, user, pw := seedUser(t, db)
		token := wave29Login(t, h, user, pw)
		peer, peerUser, peerPW := seedUser(t, db)
		peerToken := wave29Login(t, h, peerUser, peerPW)

		peerStatus, peerRaw := wave29ImportReq(t.Context(), h, peerToken, "peer.txt", "他户样本", []byte("第一章 保留\n他户正文不受影响。"))
		if peerStatus != http.StatusCreated {
			t.Fatalf("peer seed HTTP=%d body=%s", peerStatus, peerRaw)
		}
		peerBookID := decodeImport(t, peerRaw).Book.ID
		peerDBBefore := wave20Library(t, db, peer)
		peerFilesBefore := wave29RelFiles(t, root)

		v1 := "VOL1-START\n这里是首卷中段正文。\nVOL1-END"
		v2 := "VOL2-START\n这里是次卷中段正文。\nVOL2-END"
		payload := []byte("第一卷 启程\n" + v1 + "\n\n第二卷 征途\n" + v2 + "\n")

		status, raw := wave29ImportReq(t.Context(), h, token, "volumes-short.txt", "纯卷短书", payload)
		t.Logf("CF-0066 short_volumes HTTP=%d body=%s", status, raw)
		if status != http.StatusCreated {
			t.Fatalf("want HTTP 201 for non-empty short volume TXT, got HTTP=%d body=%s", status, raw)
		}
		res := decodeImport(t, raw)
		bookID := res.Book.ID
		localSrc := localSourceIDOf(t, db, uid)

		bookRow := dbString(t, db, `SELECT concat_ws('|',id,user_id,active_source_id,book_type,total_chapters,file_hash) FROM books WHERE id=$1`, bookID)
		wantBook := fmt.Sprintf("%s|%s|%s|local|2|%s", bookID, uid, localSrc, res.FileHash)
		if bookRow != wantBook || res.ChapterCount != 2 || dbInt(t, db, `SELECT count(*) FROM books WHERE user_id=$1`, uid) != 1 {
			t.Fatalf("persisted book=%s want=%s", bookRow, wantBook)
		}

		wantChapters := []struct {
			sortOrder int
			idx       string
			isVol     bool
			title     string
			body      string
		}{
			{0, "0", false, "第一卷 启程", v1},
			{1, "1", false, "第二卷 征途", v2},
		}
		rows, err := db.Query(t.Context(), `SELECT sort_order, COALESCE(chapter_index::text,'NULL'), is_volume, title, source_id FROM chapters WHERE book_id=$1 ORDER BY sort_order`, bookID)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		for rows.Next() {
			var so int
			var idx, title string
			var isVol bool
			var sid uuid.UUID
			if err := rows.Scan(&so, &idx, &isVol, &title, &sid); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if count >= len(wantChapters) {
				t.Errorf("unexpected extra chapter row: so=%d title=%q", so, title)
				count++
				continue
			}
			w := wantChapters[count]
			if so != w.sortOrder || idx != w.idx || isVol != w.isVol || title != w.title || sid != localSrc {
				t.Errorf("row[%d] got (%d,%s,%t,%q,%s) want (%d,%s,%t,%q,%s)", count, so, idx, isVol, title, sid, w.sortOrder, w.idx, w.isVol, w.title, localSrc)
			}
			count++
		}
		rows.Close()
		if count != len(wantChapters) {
			t.Fatalf("chapter rows=%d want %d", count, len(wantChapters))
		}

		allFiles := wave29RelFiles(t, root)
		wantKeys := map[string]string{
			fmt.Sprintf("local/%s/0.txt", peerBookID): peerFilesBefore[fmt.Sprintf("local/%s/0.txt", peerBookID)],
			fmt.Sprintf("local/%s/0.txt", bookID):     v1,
			fmt.Sprintf("local/%s/1.txt", bookID):     v2,
		}
		if !reflect.DeepEqual(allFiles, wantKeys) {
			t.Fatalf("storage file map mismatch (possible orphan or content diff): got_keys=%d want_keys=%d", len(allFiles), len(wantKeys))
		}
		for i, w := range wantChapters {
			cStatus, cRaw := wave29Do(t.Context(), h, http.MethodGet, fmt.Sprintf("/api/v1/books/%s/content?chapter_index=%d", bookID, i), token, "", nil)
			var body struct {
				Content string `json:"content"`
			}
			if cStatus != http.StatusOK || json.Unmarshal(cRaw, &body) != nil || body.Content != w.body {
				t.Errorf("HTTP content[%d] status=%d sha=%s want_sha=%s", i, cStatus, wave29SHA256(body.Content), wave29SHA256(w.body))
			}
		}
		if wave20Library(t, db, peer) != peerDBBefore {
			t.Error("unrelated peer tenant DB state changed")
		}
	})

	t.Run("boundary_and_long_volume_with_empty_heading", func(t *testing.T) {
		h, db, root := wave29NewHandler(t, nil)
		uid, user, pw := seedUser(t, db)
		token := wave29Login(t, h, user, pw)
		peer, peerUser, peerPW := seedUser(t, db)
		peerToken := wave29Login(t, h, peerUser, peerPW)

		peerStatus, peerRaw := wave29ImportReq(t.Context(), h, peerToken, "peer2.txt", "他户样本二", []byte("第一章 保留\n他户正文二。"))
		if peerStatus != http.StatusCreated {
			t.Fatalf("peer seed HTTP=%d body=%s", peerStatus, peerRaw)
		}
		peerBookID := decodeImport(t, peerRaw).Book.ID
		peerDBBefore := wave20Library(t, db, peer)
		peerFileKey := fmt.Sprintf("local/%s/0.txt", peerBookID)
		peerFileContent := wave29RelFiles(t, root)[peerFileKey]

		v1 := wave29SizedText("V1-HEAD:", ":V1-MID:", ":V1-TAIL", 50000)
		v2 := wave29SizedText("V2-HEAD:", ":V2-MID:", ":V2-TAIL", 50120)
		payload := []byte("第一卷 五万边界\n" + v1 + "\n\n第二卷 越界长卷\n" + v2 + "\n\n第三卷 纯卷名\n")
		if len(payload) > 512*1024 {
			t.Fatalf("sample exceeds 512KiB safety cap: %d", len(payload))
		}

		status, raw := wave29ImportReq(t.Context(), h, token, "volumes-long.txt", "纯卷长书", payload)
		t.Logf("CF-0066 boundary_and_long HTTP=%d payload_bytes=%d", status, len(payload))
		if status != http.StatusCreated {
			t.Fatalf("want HTTP 201, got HTTP=%d body=%s", status, raw)
		}
		res := decodeImport(t, raw)
		bookID := res.Book.ID
		localSrc := localSourceIDOf(t, db, uid)

		v2Runes := []rune(v2)
		v2Part1 := string(v2Runes[:50000])
		v2Part2 := string(v2Runes[50000:])

		bookRow := dbString(t, db, `SELECT concat_ws('|',id,user_id,active_source_id,book_type,total_chapters,file_hash) FROM books WHERE id=$1`, bookID)
		wantBook := fmt.Sprintf("%s|%s|%s|local|3|%s", bookID, uid, localSrc, res.FileHash)
		if bookRow != wantBook || res.ChapterCount != 3 {
			t.Fatalf("persisted book=%s want=%s (response chapter_count=%d)", bookRow, wantBook, res.ChapterCount)
		}

		type rowInfo struct {
			sortOrder int
			idx       string
			isVol     bool
			title     string
		}
		wantRows := []rowInfo{
			{0, "0", false, "第一卷 五万边界"},
			{1, "1", false, "第二卷 越界长卷"},
			{2, "2", false, "第二卷 越界长卷 (2)"},
			{3, "NULL", true, "第三卷 纯卷名"},
		}
		rows, err := db.Query(t.Context(), `SELECT sort_order, COALESCE(chapter_index::text,'NULL'), is_volume, title FROM chapters WHERE book_id=$1 ORDER BY sort_order`, bookID)
		if err != nil {
			t.Fatal(err)
		}
		var gotRows []rowInfo
		for rows.Next() {
			var ri rowInfo
			if err := rows.Scan(&ri.sortOrder, &ri.idx, &ri.isVol, &ri.title); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			gotRows = append(gotRows, ri)
		}
		rows.Close()
		t.Logf("CF-0066 persisted chapters=%+v", gotRows)
		if !reflect.DeepEqual(gotRows, wantRows) {
			t.Fatalf("chapter rows mismatch:\n got=%+v\nwant=%+v", gotRows, wantRows)
		}

		allFiles := wave29RelFiles(t, root)
		wantFiles := map[string]string{
			peerFileKey:                           peerFileContent,
			fmt.Sprintf("local/%s/0.txt", bookID): v1,
			fmt.Sprintf("local/%s/1.txt", bookID): v2Part1,
			fmt.Sprintf("local/%s/2.txt", bookID): v2Part2,
		}
		if len(allFiles) != len(wantFiles) {
			t.Fatalf("file count=%d want %d (no orphan or empty-volume file allowed)", len(allFiles), len(wantFiles))
		}
		for k, wantBody := range wantFiles {
			gotBody, ok := allFiles[k]
			if !ok || gotBody != wantBody {
				t.Errorf("file %s ok=%t got_sha=%s want_sha=%s", k, ok, wave29SHA256(gotBody), wave29SHA256(wantBody))
			}
		}

		readChapter := func(idx int) string {
			t.Helper()
			cStatus, cRaw := wave29Do(t.Context(), h, http.MethodGet, fmt.Sprintf("/api/v1/books/%s/content?chapter_index=%d", bookID, idx), token, "", nil)
			var out struct {
				Content string `json:"content"`
			}
			if cStatus != http.StatusOK || json.Unmarshal(cRaw, &out) != nil {
				t.Fatalf("content[%d] HTTP=%d", idx, cStatus)
			}
			return out.Content
		}
		got0 := readChapter(0)
		got1 := readChapter(1)
		got2 := readChapter(2)
		if got0 != v1 {
			t.Errorf("HTTP vol1 mismatch: got_sha=%s want_sha=%s", wave29SHA256(got0), wave29SHA256(v1))
		}
		if got1+got2 != v2 {
			t.Errorf("HTTP spliced vol2 mismatch: got_runes=%d sha=%s want_runes=%d sha=%s", len([]rune(got1+got2)), wave29SHA256(got1+got2), len([]rune(v2)), wave29SHA256(v2))
		}
		t.Logf("CF-0066 verified vol1_sha=%s vol2_spliced_sha=%s empty_vol_marker=preserved peer_unchanged=%t",
			wave29SHA256(got0), wave29SHA256(got1+got2), wave20Library(t, db, peer) == peerDBBefore)
		if wave20Library(t, db, peer) != peerDBBefore {
			t.Error("unrelated peer tenant DB state changed")
		}
	})
}

type wave29UniqueTrace struct {
	mode      string
	hitUnique atomic.Bool
	injected  atomic.Bool
	uniqueCh  chan string
	hashErrCh chan error
}

type wave29HashCtxKey struct{}

func (tr *wave29UniqueTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if tr.hitUnique.Load() && strings.Contains(data.SQL, "FROM books WHERE user_id = $1 AND file_hash = $2") {
		if tr.mode == "cancel" && tr.injected.CompareAndSwap(false, true) {
			cctx, cancel := context.WithCancel(ctx)
			cancel()
			return context.WithValue(cctx, wave29HashCtxKey{}, true)
		}
		if tr.mode == "pg_error" && tr.injected.CompareAndSwap(false, true) {
			return context.WithValue(ctx, wave29HashCtxKey{}, true)
		}
	}
	return ctx
}

func (tr *wave29UniqueTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	var pg *pgconn.PgError
	if errors.As(data.Err, &pg) && pg.Code == "23505" {
		tr.hitUnique.Store(true)
		select {
		case tr.uniqueCh <- pg.Code + "/" + pg.ConstraintName:
		default:
		}
	}
	if ctx.Value(wave29HashCtxKey{}) == true {
		select {
		case tr.hashErrCh <- data.Err:
		default:
		}
	}
}

func TestWave29CF0049ConcurrentExplicitTitleImport(t *testing.T) {
	runConcurrentPair := func(t *testing.T, titleA, titleB string, payloadA, payloadB []byte, wantStatusA int) {
		t.Helper()
		trace := &wave29UniqueTrace{uniqueCh: make(chan string, 4), hashErrCh: make(chan error, 4)}
		var store *wave21GateStorage
		h, db, root := wave29NewHandler(t, func(pool *pgxpool.Pool, deps *api.Deps) {
			cfg := pool.Config()
			cfg.ConnConfig.Tracer = trace
			cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
			cfg.MaxConns = 4
			target, err := pgxpool.NewWithConfig(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(target.Close)
			store = &wave21GateStorage{Provider: deps.Storage, ready: make(chan string, 1), release: make(chan struct{})}
			deps.Import = service.NewImportService(target, store, nil)
		})
		uid, user, pw := seedUser(t, db)
		token := wave29Login(t, h, user, pw)
		peer, peerUser, peerPW := seedUser(t, db)
		peerToken := wave29Login(t, h, peerUser, peerPW)
		if st, _ := wave29ImportReq(t.Context(), h, peerToken, "peer.txt", "他户书", []byte("第一章 他户\n他户正文")); st != http.StatusCreated {
			t.Fatalf("peer seed HTTP=%d", st)
		}
		peerBefore := wave20Library(t, db, peer)

		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		type resp struct {
			status int
			body   []byte
		}
		chA := make(chan resp, 1)
		store.armed.Store(true)
		go func() {
			st, b := wave29ImportReq(ctx, h, token, "bookA.txt", titleA, payloadA)
			chA <- resp{st, b}
		}()

		var loserKey string
		select {
		case loserKey = <-store.ready:
		case early := <-chA:
			t.Fatalf("request A finished before gate: HTTP=%d body=%s", early.status, early.body)
		case <-ctx.Done():
			t.Fatal("request A did not reach storage gate")
		}

		// Request B runs concurrently while A is paused after passing initial GetByFileHash & FindByNormalized.
		stB, bodyB := wave29ImportReq(ctx, h, token, "bookB.txt", titleB, payloadB)
		if stB != http.StatusCreated {
			t.Fatalf("winner request B HTTP=%d body=%s", stB, bodyB)
		}
		winRes := decodeImport(t, bodyB)

		close(store.release)
		resA := <-chA

		var constraint string
		select {
		case constraint = <-trace.uniqueCh:
		default:
			t.Fatalf("did not observe real PG 23505 unique constraint violation (A HTTP=%d)", resA.status)
		}

		loserPrefix := strings.SplitN(loserKey, "/", 3)[0] + "/" + strings.SplitN(loserKey, "/", 3)[1] + "/"
		filesAfter := wave29RelFiles(t, root)
		loserFilesLeft := 0
		for k := range filesAfter {
			if strings.HasPrefix(k, loserPrefix) {
				loserFilesLeft++
			}
		}
		winnerKey := fmt.Sprintf("local/%s/0.txt", winRes.Book.ID)
		_, winnerIntact := filesAfter[winnerKey]
		bookCount := dbInt(t, db, `SELECT count(*) FROM books WHERE user_id=$1`, uid)

		t.Logf("CF-0049 titleA=%q titleB=%q constraint=%s winner_id=%s winner_HTTP=%d loser_HTTP=%d loser_key=%s loser_left=%d winner_intact=%t db_books=%d",
			titleA, titleB, constraint, winRes.Book.ID, stB, resA.status, loserKey, loserFilesLeft, winnerIntact, bookCount)

		if resA.status != wantStatusA {
			t.Errorf("request A HTTP=%d want %d body=%s", resA.status, wantStatusA, resA.body)
		}
		if bookCount != 1 || !winnerIntact || loserFilesLeft != 0 || wave20Library(t, db, peer) != peerBefore {
			t.Errorf("persistence/cleanup invariant failed: bookCount=%d winnerIntact=%t loserFilesLeft=%d", bookCount, winnerIntact, loserFilesLeft)
		}
		if wantStatusA == http.StatusOK && resA.status == http.StatusOK {
			gotA := decodeImport(t, resA.body)
			if gotA.Book.ID != winRes.Book.ID || gotA.ChapterCount != winRes.ChapterCount || gotA.FileHash != winRes.FileHash {
				t.Errorf("idempotent response mismatch: gotA=%+v winner=%+v", gotA, winRes)
			}
			// Verify winner prose is still readable via HTTP.
			cSt, cBody := wave29Do(ctx, h, http.MethodGet, fmt.Sprintf("/api/v1/books/%s/content?chapter_index=0", winRes.Book.ID), token, "", nil)
			if cSt != http.StatusOK || !strings.Contains(string(cBody), "并发正文内容") {
				t.Errorf("winner chapter readback failed: HTTP=%d body=%s", cSt, cBody)
			}
		}
		if wantStatusA == http.StatusConflict && resA.status == http.StatusConflict {
			if wave15ErrorCode(t, resA.body) != "conflict" {
				t.Errorf("want conflict code, got body=%s", resA.body)
			}
		}
	}

	samePayload := []byte("第一章 并发\n并发正文内容首尾完整。")
	diffPayload := []byte("第一章 另一文件\n完全不同的另一本书正文。")

	t.Run("same_file_same_explicit_title", func(t *testing.T) {
		runConcurrentPair(t, "并发显式标题", "并发显式标题", samePayload, samePayload, http.StatusOK)
	})
	t.Run("same_file_distinct_explicit_titles_uq_file_hash", func(t *testing.T) {
		runConcurrentPair(t, "显式标题甲", "显式标题乙", samePayload, samePayload, http.StatusOK)
	})
	t.Run("different_file_same_explicit_title_stays_409", func(t *testing.T) {
		runConcurrentPair(t, "显式冲突标题", "显式冲突标题", samePayload, diffPayload, http.StatusConflict)
	})

	t.Run("sequential_retry_and_cross_tenant", func(t *testing.T) {
		h, db, root := wave29NewHandler(t, nil)
		uidA, userA, pwA := seedUser(t, db)
		tokenA := wave29Login(t, h, userA, pwA)
		uidB, userB, pwB := seedUser(t, db)
		tokenB := wave29Login(t, h, userB, pwB)

		st1, b1 := wave29ImportReq(t.Context(), h, tokenA, "seq.txt", "顺序显式标题", samePayload)
		if st1 != http.StatusCreated {
			t.Fatalf("first import HTTP=%d body=%s", st1, b1)
		}
		idA := decodeImport(t, b1).Book.ID
		libABefore := wave20Library(t, db, uidA)

		// Sequential same-file retry -> 200 idempotent.
		st2, b2 := wave29ImportReq(t.Context(), h, tokenA, "seq.txt", "顺序显式标题", samePayload)
		if st2 != http.StatusOK || decodeImport(t, b2).Book.ID != idA || wave20Library(t, db, uidA) != libABefore {
			t.Errorf("sequential retry failed: HTTP=%d body=%s", st2, b2)
		}

		// Sequential different file + same explicit title -> 409 conflict.
		st3, b3 := wave29ImportReq(t.Context(), h, tokenA, "seq2.txt", "顺序显式标题", diffPayload)
		if st3 != http.StatusConflict || wave15ErrorCode(t, b3) != "conflict" || wave20Library(t, db, uidA) != libABefore {
			t.Errorf("sequential different file same explicit title: HTTP=%d body=%s", st3, b3)
		}

		// Cross-tenant identical file + explicit title -> 201 independent.
		st4, b4 := wave29ImportReq(t.Context(), h, tokenB, "seq.txt", "顺序显式标题", samePayload)
		if st4 != http.StatusCreated {
			t.Fatalf("cross-tenant import HTTP=%d body=%s", st4, b4)
		}
		idB := decodeImport(t, b4).Book.ID
		if idB == idA || dbInt(t, db, `SELECT count(*) FROM books WHERE user_id=$1`, uidB) != 1 || wave20Library(t, db, uidA) != libABefore {
			t.Errorf("cross-tenant isolation failed: idA=%s idB=%s", idA, idB)
		}
		files := wave29RelFiles(t, root)
		if len(files) != 2 {
			t.Errorf("expected exactly 2 stored chapter files across 2 tenants, got %d", len(files))
		}
	})

	t.Run("non_unique_error_and_cancel_not_swallowed", func(t *testing.T) {
		for _, mode := range []string{"pg_error", "cancel"} {
			t.Run(mode, func(t *testing.T) {
				trace := &wave29UniqueTrace{mode: mode, uniqueCh: make(chan string, 4), hashErrCh: make(chan error, 4)}
				var store *wave21GateStorage
				var patched atomic.Bool
				h, db, root := wave29NewHandler(t, func(pool *pgxpool.Pool, deps *api.Deps) {
					cfg := pool.Config()
					cfg.ConnConfig.Tracer = trace
					cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
					cfg.MaxConns = 2
					cfg.PrepareConn = func(ctx context.Context, c *pgx.Conn) (bool, error) {
						if mode == "pg_error" && trace.hitUnique.Load() && patched.CompareAndSwap(false, true) {
							_, err := c.Exec(ctx, "SET search_path TO pg_catalog")
							return err == nil, err
						}
						return true, nil
					}
					target, err := pgxpool.NewWithConfig(t.Context(), cfg)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(target.Close)
					store = &wave21GateStorage{Provider: deps.Storage, ready: make(chan string, 1), release: make(chan struct{})}
					deps.Import = service.NewImportService(target, store, nil)
				})
				uid, user, pw := seedUser(t, db)
				token := wave29Login(t, h, user, pw)
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()

				type resp struct {
					status int
					body   []byte
				}
				chA := make(chan resp, 1)
				store.armed.Store(true)
				go func() {
					st, b := wave29ImportReq(ctx, h, token, "errA.txt", "故障显式标题", samePayload)
					chA <- resp{st, b}
				}()
				loserKey := <-store.ready
				stB, bodyB := wave29ImportReq(ctx, h, token, "errB.txt", "故障显式标题", samePayload)
				if stB != http.StatusCreated {
					t.Fatalf("winner HTTP=%d body=%s", stB, bodyB)
				}
				winID := decodeImport(t, bodyB).Book.ID
				close(store.release)
				resA := <-chA
				var cause error
				select {
				case cause = <-trace.hashErrCh:
				default:
				}
				t.Logf("CF-0049 mode=%s HTTP=%d code=%s cause=%v loser_key=%s", mode, resA.status, wave15ErrorCode(t, resA.body), cause, loserKey)
				if resA.status != http.StatusInternalServerError || wave15ErrorCode(t, resA.body) != "internal_error" {
					t.Errorf("mode=%s must not swallow error as 200/409: HTTP=%d body=%s", mode, resA.status, resA.body)
				}
				files := wave29RelFiles(t, root)
				if _, ok := files[fmt.Sprintf("local/%s/0.txt", winID)]; !ok || len(files) != 1 || dbInt(t, db, `SELECT count(*) FROM books WHERE user_id=$1`, uid) != 1 {
					t.Errorf("winner or cleanup invariant broken: files=%d", len(files))
				}
			})
		}
	})
}

func TestWave29CF0026SourceImportEmptyAndNull(t *testing.T) {
	h, db, _ := wave29NewHandler(t, nil)
	uid, user, pw := seedUser(t, db)
	token := wave29Login(t, h, user, pw)
	peer, peerUser, peerPW := seedUser(t, db)
	peerToken := wave29Login(t, h, peerUser, peerPW)

	existingURL := "https://existing.wave29.invalid/src"
	seedSource(t, db, uid, existingURL, "{}")
	peerURL := "https://peer.wave29.invalid/src"
	seedSource(t, db, peer, peerURL, "{}")

	snapshot := func(u uuid.UUID) string {
		return dbString(t, db, `SELECT coalesce(jsonb_agg(to_jsonb(s) ORDER BY id)::text,'[]') FROM book_sources s WHERE user_id=$1`, u)
	}
	userBefore := snapshot(uid)
	peerBefore := snapshot(peer)

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"inner_null", mustJSON(t, map[string]any{"format": "legado_json", "data": "null"})},
		{"inner_null_whitespace", mustJSON(t, map[string]any{"format": "legado_json", "data": " \r\n\t null \n "})},
		{"inner_null_yreader_export", mustJSON(t, map[string]any{"format": "yreader_export", "data": "null"})},
		{"inner_null_dry_run", mustJSON(t, map[string]any{"format": "legado_json", "data": "null", "dry_run": true})},
		{"outer_null_body", []byte("null")},
		{"outer_missing_data", []byte(`{"format":"legado_json"}`)},
		{"outer_data_null", []byte(`{"format":"legado_json","data":null}`)},
		{"inner_empty_string", mustJSON(t, map[string]any{"format": "legado_json", "data": ""})},
		{"inner_whitespace_only", mustJSON(t, map[string]any{"format": "legado_json", "data": " \t\r\n "})},
		{"inner_invalid_json", mustJSON(t, map[string]any{"format": "legado_json", "data": "{broken"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, raw := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/sources/import", token, "application/json", tc.body)
			code := wave15ErrorCode(t, raw)
			unchanged := snapshot(uid) == userBefore && snapshot(peer) == peerBefore
			t.Logf("CF-0026 reject case=%s HTTP=%d code=%s db_unchanged=%t body=%s", tc.name, st, code, unchanged, raw)
			if st != http.StatusBadRequest || code != "validation_error" || !unchanged || strings.Contains(string(raw), "SQLSTATE") {
				t.Errorf("case=%s want 400 validation_error with zero writes, got HTTP=%d code=%s unchanged=%t", tc.name, st, code, unchanged)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		format string
		data   string
		dryRun bool
	}{
		{"empty_array", "legado_json", "[]", false},
		{"empty_array_whitespace", "legado_json", " \n [ \t ] \r\n ", false},
		{"empty_array_dry_run", "legado_json", "[]", true},
		{"empty_array_yreader_export", "yreader_export", "[]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := mustJSON(t, map[string]any{"format": tc.format, "data": tc.data, "dry_run": tc.dryRun})
			st, raw := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/sources/import", token, "application/json", body)
			unchanged := snapshot(uid) == userBefore && snapshot(peer) == peerBefore
			t.Logf("CF-0026 empty_array case=%s HTTP=%d db_unchanged=%t body=%s", tc.name, st, unchanged, raw)
			if st != http.StatusOK || !unchanged {
				t.Fatalf("want HTTP 200 and zero DB writes, got HTTP=%d unchanged=%t", st, unchanged)
			}
			var rep api.ImportResult
			if err := json.Unmarshal(raw, &rep); err != nil {
				t.Fatalf("decode ImportResult: %v", err)
			}
			if rep.Imported != 0 || rep.Skipped != 0 || rep.Updated != 0 || len(rep.Failed) != 0 ||
				rep.DryRun != tc.dryRun || rep.ImportedCount == nil || *rep.ImportedCount != 0 ||
				rep.OverwrittenCount == nil || *rep.OverwrittenCount != 0 ||
				rep.DuplicateCount == nil || *rep.DuplicateCount != 0 || rep.Duplicates == nil || len(*rep.Duplicates) != 0 {
				t.Errorf("unexpected empty-array ImportResult: %+v", rep)
			}
		})
	}

	t.Run("inner_json_string_null_rejected", func(t *testing.T) {
		body := mustJSON(t, map[string]any{"format": "legado_json", "data": `"null"`})
		st, raw := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/sources/import", token, "application/json", body)
		unchanged := snapshot(uid) == userBefore && snapshot(peer) == peerBefore
		t.Logf("CF-0026 inner_string_null HTTP=%d db_unchanged=%t body=%s", st, unchanged, raw)
		code := wave15ErrorCode(t, raw)
		if st != http.StatusBadRequest || code != "validation_error" || !unchanged {
			t.Errorf("scalar string must be rejected with zero writes: HTTP=%d unchanged=%t body=%s", st, unchanged, raw)
		}
	})

	t.Run("valid_array_and_single_object", func(t *testing.T) {
		arrURL := "https://arr.wave29.invalid/src"
		objURL := "https://obj.wave29.invalid/src"
		st1, raw1 := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/sources/import", token, "application/json",
			mustJSON(t, map[string]any{"format": "legado_json", "data": fmt.Sprintf(`[{"bookSourceUrl":%q,"bookSourceName":"数组源"}]`, arrURL)}))
		var r1 api.ImportResult
		if st1 != http.StatusOK || json.Unmarshal(raw1, &r1) != nil || r1.Imported != 1 || len(r1.Failed) != 0 {
			t.Fatalf("valid array import failed: HTTP=%d body=%s", st1, raw1)
		}
		st2, raw2 := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/sources/import", token, "application/json",
			mustJSON(t, map[string]any{"format": "legado_json", "data": fmt.Sprintf(`{"bookSourceUrl":%q,"bookSourceName":"单对象源"}`, objURL)}))
		var r2 api.ImportResult
		if st2 != http.StatusOK || json.Unmarshal(raw2, &r2) != nil || r2.Imported != 1 || len(r2.Failed) != 0 {
			t.Fatalf("single object import failed: HTTP=%d body=%s", st2, raw2)
		}
		if sourceCount(t, db, uid) != 3 || snapshot(peer) != peerBefore {
			t.Errorf("expected 3 sources for user and peer untouched; count=%d", sourceCount(t, db, uid))
		}
		// Peer token still sees only its own source.
		pSt, pRaw := wave29Do(t.Context(), h, http.MethodGet, "/api/v1/sources", peerToken, "", nil)
		if pSt != http.StatusOK || decodeWave14[api.SourcePage](t, pRaw).Total != 1 {
			t.Errorf("peer source isolation failed: HTTP=%d body=%s", pSt, pRaw)
		}
	})
}

func TestWave29CF0024ReplaceRuleUTF8ByteBounds(t *testing.T) {
	h, db, _ := wave29NewHandler(t, nil)
	uid, user, pw := seedUser(t, db)
	token := wave29Login(t, h, user, pw)

	rowsSnapshot := func() string {
		return dbString(t, db, `SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY id)::text,'[]') FROM replace_rules r WHERE user_id=$1`, uid)
	}

	// Seed a baseline rule for PUT update testing.
	st0, raw0 := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/replace-rules", token, "application/json",
		mustJSON(t, map[string]any{"name": "seed", "pattern": "abc", "replacement": "xyz"}))
	if st0 != http.StatusCreated {
		t.Fatalf("seed replace rule HTTP=%d body=%s", st0, raw0)
	}
	ruleID := decodeWave14[api.ReplaceRule](t, raw0).Id

	cases := []struct {
		name        string
		pattern     string
		replacement string
		valid       bool
	}{
		{"ascii_1023", strings.Repeat("a", 1023), strings.Repeat("b", 1023), true},
		{"ascii_1024_independent", strings.Repeat("a", 1024), strings.Repeat("b", 1024), true},
		{"ascii_pattern_1025", strings.Repeat("a", 1025), "ok", false},
		{"ascii_replacement_1025", "ok", strings.Repeat("b", 1025), false},
		{"utf8_3byte_1024", strings.Repeat("字", 341) + "a", strings.Repeat("替", 341) + "b", true},
		{"utf8_3byte_pattern_1026", strings.Repeat("字", 342), "ok", false},
		{"utf8_3byte_replacement_1026", "ok", strings.Repeat("替", 342), false},
		{"utf8_4byte_1024", strings.Repeat("𠀀", 256), strings.Repeat("𠀁", 256), true},
		{"utf8_4byte_pattern_1028", strings.Repeat("𠀀", 257), "ok", false},
		{"utf8_4byte_replacement_1028", "ok", strings.Repeat("𠀁", 257), false},
		{"empty_replacement_allowed", "valid_pat", "", true},
		{"empty_pattern_rejected", "", "rep", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := mustJSON(t, map[string]any{
				"name":        "rule-" + tc.name,
				"pattern":     tc.pattern,
				"replacement": tc.replacement,
				"scope":       "content",
			})
			for _, op := range []struct {
				method string
				path   string
				wantOK int
			}{
				{http.MethodPost, "/api/v1/replace-rules", http.StatusCreated},
				{http.MethodPut, "/api/v1/replace-rules/" + ruleID.String(), http.StatusOK},
			} {
				before := rowsSnapshot()
				st, raw := wave29Do(t.Context(), h, op.method, op.path, token, "application/json", payload)
				after := rowsSnapshot()
				t.Logf("CF-0024 %s %s pat_bytes=%d rep_bytes=%d HTTP=%d unchanged=%t", op.method, tc.name, len(tc.pattern), len(tc.replacement), st, before == after)
				if !tc.valid {
					if st != http.StatusBadRequest || wave15ErrorCode(t, raw) != "validation_error" || before != after {
						t.Errorf("%s %s want 400 validation_error with zero writes; got HTTP=%d body=%s", op.method, tc.name, st, raw)
					}
					continue
				}
				if st != op.wantOK {
					t.Errorf("%s %s want HTTP=%d got %d body=%s", op.method, tc.name, op.wantOK, st, raw)
					continue
				}
				got := decodeWave14[api.ReplaceRule](t, raw)
				var storedPat, storedRep string
				if err := db.QueryRow(t.Context(), `SELECT pattern, replacement FROM replace_rules WHERE user_id=$1 AND id=$2`, uid, got.Id).Scan(&storedPat, &storedRep); err != nil {
					t.Fatalf("readback rule %s: %v", got.Id, err)
				}
				if got.Pattern != tc.pattern || got.Replacement != tc.replacement || storedPat != tc.pattern || storedRep != tc.replacement {
					t.Errorf("%s %s persisted/returned value altered (truncation forbidden)", op.method, tc.name)
				}
			}
		})
	}

	t.Run("historical_oversized_row_remains_readable", func(t *testing.T) {
		legacyPat := strings.Repeat("旧", 400) // 1200 UTF-8 bytes
		legacyRep := strings.Repeat("值", 400) // 1200 UTF-8 bytes
		var legacyID uuid.UUID
		if err := db.QueryRow(t.Context(),
			`INSERT INTO replace_rules (user_id, name, group_name, pattern, replacement, scope, is_enabled, order_index)
			 VALUES ($1, 'legacy-oversized', '默认', $2, $3, 'content', true, 99) RETURNING id`,
			uid, legacyPat, legacyRep).Scan(&legacyID); err != nil {
			t.Fatalf("seed legacy oversized row: %v", err)
		}
		st, raw := wave29Do(t.Context(), h, http.MethodGet, "/api/v1/replace-rules", token, "", nil)
		if st != http.StatusOK {
			t.Fatalf("list replace rules HTTP=%d body=%s", st, raw)
		}
		var list []api.ReplaceRule
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		found := false
		for _, item := range list {
			if item.Id == legacyID {
				found = true
				if item.Pattern != legacyPat || item.Replacement != legacyRep {
					t.Errorf("legacy oversized rule was modified on read")
				}
			}
		}
		if !found {
			t.Errorf("legacy oversized rule %s missing from list", legacyID)
		}
	})
}

func TestWave29CF0035BookmarkErrorContract(t *testing.T) {
	h, db, _ := wave29NewHandler(t, nil)
	uidA, userA, pwA := seedUser(t, db)
	tokenA := wave29Login(t, h, userA, pwA)
	uidB, userB, pwB := seedUser(t, db)
	tokenB := wave29Login(t, h, userB, pwB)

	// Seed one book for A and one book for B via real local import.
	stA, rawA := wave29ImportReq(t.Context(), h, tokenA, "a.txt", "甲书", []byte("第一章 甲\n甲书正文"))
	if stA != http.StatusCreated {
		t.Fatalf("seed book A HTTP=%d body=%s", stA, rawA)
	}
	bookA := decodeImport(t, rawA).Book.ID

	stB, rawB := wave29ImportReq(t.Context(), h, tokenB, "b.txt", "乙书", []byte("第一章 乙\n乙书正文"))
	if stB != http.StatusCreated {
		t.Fatalf("seed book B HTTP=%d body=%s", stB, rawB)
	}
	bookB := decodeImport(t, rawB).Book.ID

	bmSnapshot := func(u uuid.UUID) string {
		return dbString(t, db, `SELECT coalesce(jsonb_agg(to_jsonb(b) ORDER BY id)::text,'[]') FROM bookmarks b WHERE user_id=$1`, u)
	}

	// 1. Valid bookmark on own book -> 201 Created.
	body := mustJSON(t, map[string]any{"chapter_index": 0, "char_offset": 4, "chapter_title": "第一章 甲"})
	stCreate, rawCreate := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/books/"+bookA.String()+"/bookmarks", tokenA, "application/json", body)
	if stCreate != http.StatusCreated {
		t.Fatalf("valid bookmark HTTP=%d body=%s", stCreate, rawCreate)
	}
	if dbInt(t, db, `SELECT count(*) FROM bookmarks WHERE user_id=$1 AND book_id=$2`, uidA, bookA) != 1 {
		t.Fatalf("valid bookmark not persisted")
	}

	snapA := bmSnapshot(uidA)
	snapB := bmSnapshot(uidB)

	// 2. Duplicate bookmark on own book -> 409 conflict, zero extra writes.
	stDup, rawDup := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/books/"+bookA.String()+"/bookmarks", tokenA, "application/json", body)
	if stDup != http.StatusConflict || wave15ErrorCode(t, rawDup) != "conflict" || bmSnapshot(uidA) != snapA {
		t.Errorf("duplicate bookmark: HTTP=%d body=%s", stDup, rawDup)
	}

	// 3. Missing book vs other user's book -> identical 400 validation_error class & message, zero writes.
	stMiss, rawMiss := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/books/"+uuid.NewString()+"/bookmarks", tokenA, "application/json", body)
	stForeign, rawForeign := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/books/"+bookB.String()+"/bookmarks", tokenA, "application/json", body)

	var errMiss, errForeign api.ErrorResponse
	_ = json.Unmarshal(rawMiss, &errMiss)
	_ = json.Unmarshal(rawForeign, &errForeign)
	t.Logf("CF-0035 missing=(HTTP=%d code=%s msg=%q) foreign=(HTTP=%d code=%s msg=%q) snapA_unchanged=%t snapB_unchanged=%t",
		stMiss, errMiss.Error.Code, errMiss.Error.Message, stForeign, errForeign.Error.Code, errForeign.Error.Message,
		bmSnapshot(uidA) == snapA, bmSnapshot(uidB) == snapB)

	if stMiss != http.StatusBadRequest || stForeign != http.StatusBadRequest {
		t.Errorf("want 400 for both missing and foreign book: miss=%d foreign=%d", stMiss, stForeign)
	}
	if errMiss.Error.Code != "validation_error" || errForeign.Error.Code != "validation_error" || errMiss.Error.Message != errForeign.Error.Message {
		t.Errorf("missing vs foreign error envelope leaked difference: miss=%+v foreign=%+v", errMiss.Error, errForeign.Error)
	}
	if bmSnapshot(uidA) != snapA || bmSnapshot(uidB) != snapB {
		t.Errorf("rejected bookmark request mutated bookmarks table")
	}

	// 4. Unauthenticated request -> 401 unauthorized, zero writes.
	stUnauth, rawUnauth := wave29Do(t.Context(), h, http.MethodPost, "/api/v1/books/"+bookA.String()+"/bookmarks", "", "application/json", body)
	if stUnauth != http.StatusUnauthorized || wave15ErrorCode(t, rawUnauth) != "unauthorized" || bmSnapshot(uidA) != snapA {
		t.Errorf("unauthenticated bookmark: HTTP=%d body=%s", stUnauth, rawUnauth)
	}
}
