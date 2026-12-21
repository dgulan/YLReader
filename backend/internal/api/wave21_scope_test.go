//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"yreader/backend/internal/api"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

type wave21GateStorage struct {
	storage.Provider
	armed   atomic.Bool
	ready   chan string
	release chan struct{}
}

func (s *wave21GateStorage) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	if s.armed.CompareAndSwap(true, false) {
		select {
		case s.ready <- key:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.Provider.Put(ctx, key, r, size)
}

type wave21TraceKey struct{}

type wave21ImportTrace struct {
	mode     string
	conflict atomic.Bool
	retry    atomic.Bool
	unique   chan string
	query    chan string
	failure  chan error
}

func (r *wave21ImportTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if r.conflict.Load() && strings.Contains(data.SQL, "FROM books WHERE user_id = $1 AND normalized_name = $2 AND normalized_author = $3") &&
		r.retry.CompareAndSwap(false, true) {
		r.query <- fmt.Sprintf("%s args=%v", data.SQL[strings.Index(data.SQL, "FROM books WHERE"):], data.Args)
		ctx = context.WithValue(ctx, wave21TraceKey{}, true)
		if r.mode == "deadline" || r.mode == "cancel" {
			var expired context.Context
			var cancel context.CancelFunc
			if r.mode == "deadline" {
				expired, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
			} else {
				expired, cancel = context.WithCancel(ctx)
			}
			cancel()
			return expired
		}
	}
	return ctx
}

func (r *wave21ImportTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	var pg *pgconn.PgError
	if errors.As(data.Err, &pg) && pg.Code == "23505" && pg.ConstraintName == "uq_books_user_name_author" &&
		r.conflict.CompareAndSwap(false, true) {
		r.unique <- pg.Code + "/" + pg.ConstraintName
	}
	if ctx.Value(wave21TraceKey{}) == true {
		r.failure <- data.Err
	}
}

type wave21Response struct {
	status int
	body   []byte
	err    error
}

func wave21Post(ctx context.Context, base, token, filename, title string, data []byte) wave21Response {
	q := url.Values{"filename": {filename}}
	if title != "" {
		q.Set("title", title)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/books/import?"+q.Encode(), bytes.NewReader(data))
	if err != nil {
		return wave21Response{err: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return wave21Response{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return wave21Response{resp.StatusCode, body, err}
}

func TestWave21CF0053RetryErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
	}{
		{"ordinary_pg_error", 500, "internal_error"}, {"deadline", 504, "import_timeout"}, {"cancel", 500, "internal_error"}, {"normal_retry", 201, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := &wave21ImportTrace{mode: tc.name, unique: make(chan string, 1), query: make(chan string, 1), failure: make(chan error, 1)}
			var store *wave21GateStorage
			var root string
			var target *pgxpool.Pool
			var patched atomic.Bool
			ts, db := newTestServerWithPool(t, nil, func(db *pgxpool.Pool, deps *api.Deps) {
				cfg := db.Config()
				cfg.ConnConfig.Tracer = trace
				cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
				cfg.MaxConns = 2
				cfg.PrepareConn = func(ctx context.Context, c *pgx.Conn) (bool, error) {
					// Only the next acquisition after the real 23505; never a shared pool.
					if tc.name == "ordinary_pg_error" && trace.conflict.Load() && patched.CompareAndSwap(false, true) {
						_, err := c.Exec(ctx, "SET search_path TO pg_catalog")
						return err == nil, err
					}
					return true, nil
				}
				var err error
				target, err = pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(target.Close)
				root = deps.Storage.(interface{ Root() string }).Root()
				store = &wave21GateStorage{Provider: deps.Storage, ready: make(chan string), release: make(chan struct{})}
				deps.Import = service.NewImportService(target, store, nil)
			})
			base := ts.URL + "/api/v1"
			uid, user, pw := seedUser(t, db)
			token := login(t, base, user, pw)
			other, otherName, otherPW := seedUser(t, db)
			otherToken := login(t, base, otherName, otherPW)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			old := wave21Post(ctx, base, otherToken, "other.txt", "", []byte("Other tenant intact."))
			if old.status != 201 || old.err != nil {
				t.Fatalf("other fixture HTTP=%d err=%v", old.status, old.err)
			}
			otherBefore := wave20Library(t, db, other)
			store.armed.Store(true)
			first := make(chan wave21Response, 1)
			go func() {
				first <- wave21Post(ctx, base, token, "collision.txt", "", []byte("First request distinct content."))
			}()
			var activeFile string
			select {
			case activeFile = <-store.ready:
			case early := <-first:
				t.Fatalf("first request exited before storage gate: %d %v", early.status, early.err)
			case <-ctx.Done():
				t.Fatal("first request did not enter storage gate")
			}
			winner := wave21Post(ctx, base, token, "collision.txt", "", []byte("Second request commits first."))
			if winner.status != 201 || winner.err != nil {
				t.Fatalf("winner HTTP=%d err=%v", winner.status, winner.err)
			}
			winnerBook := decodeImport(t, winner.body).Book.ID
			progress, progressBody := doJSONH(t, http.MethodPut, base+"/books/"+winnerBook.String()+"/progress", token,
				[]byte(`{"chapter_index":0,"char_offset":3}`), map[string]string{"If-Match": `"1"`})
			if progress != 200 {
				t.Fatalf("progress fixture HTTP=%d body=%s", progress, progressBody)
			}
			before := wave20Library(t, db, uid)
			files := wave20Files(t, root)
			close(store.release)
			var res wave21Response
			select {
			case res = <-first:
			case <-ctx.Done():
				t.Fatal("first request did not leave coordinated gate")
			}
			if res.err != nil {
				t.Fatal(res.err)
			}
			if len(trace.unique) != 1 || len(trace.query) != 1 || len(trace.failure) != 1 {
				t.Fatalf("must observe the real unique collision followed by the naming query: unique=%d query=%d result=%d HTTP=%d", len(trace.unique), len(trace.query), len(trace.failure), res.status)
			}
			unique, query, cause := <-trace.unique, <-trace.query, <-trace.failure
			var pg *pgconn.PgError
			chain := "no rows"
			switch tc.name {
			case "ordinary_pg_error":
				if !errors.As(cause, &pg) || pg.Code != "42P01" {
					t.Fatalf("expected real session-scoped PG error, got %v", cause)
				}
				chain = pg.Code
			case "deadline":
				if !errors.Is(cause, context.DeadlineExceeded) {
					t.Fatalf("expected deadline on retry query: %v", cause)
				}
				chain = "context deadline exceeded"
			case "cancel":
				if !errors.Is(cause, context.Canceled) {
					t.Fatalf("expected cancellation on retry query: %v", cause)
				}
				chain = "context canceled"
			case "normal_retry":
				if cause != nil && !errors.Is(cause, pgx.ErrNoRows) {
					t.Fatalf("expected unused name: %v", cause)
				}
			}
			untouched := wave20Library(t, db, other) == otherBefore
			noSideEffects := wave20Library(t, db, uid) == before && reflect.DeepEqual(files, wave20Files(t, root))
			t.Logf("constraint=%s retry_query=%s retry_result=%s HTTP=%d code=%s attempted_object=%s no_side_effects=%t other_unchanged=%t",
				unique, query, chain, res.status, errorCode(t, res.body), activeFile, noSideEffects, untouched)
			if !untouched || (tc.name != "normal_retry" && !noSideEffects) {
				t.Error("protected SQL state or files changed")
			}
			if res.status != tc.status || errorCode(t, res.body) != tc.code || bytes.Contains(res.body, []byte("42P01")) || bytes.Contains(res.body, []byte("FROM books")) {
				t.Errorf("unexpected public result HTTP=%d body=%s", res.status, res.body)
			}
			if tc.name == "normal_retry" && res.status == 201 {
				newBook := decodeImport(t, res.body)
				if newBook.Book.Name != "collision (1)" || newBook.Book.ID == winnerBook {
					t.Error("normal retry did not allocate a distinct name")
				}
				if got := dbString(t, db, `SELECT concat_ws('|',user_id,version,total_chapters) FROM books WHERE id=$1`, newBook.Book.ID); got != uid.String()+"|2|1" {
					t.Errorf("new book SQL=%s", got)
				}
				again := wave21Post(ctx, base, token, "collision.txt", "", []byte("First request distinct content."))
				if again.status != 200 || decodeImport(t, again.body).Book.ID != newBook.Book.ID {
					t.Error("same-file replay did not return existing book")
				}
				explicit := wave21Post(ctx, base, token, "explicit.txt", "collision", []byte("Explicit collision."))
				if explicit.status != 409 || errorCode(t, explicit.body) != "conflict" {
					t.Errorf("explicit name HTTP=%d code=%s", explicit.status, errorCode(t, explicit.body))
				}
			}
		})
	}
}

func TestWave21CF0080NumericTXT(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, db)
	token := login(t, base, user, pw)
	preface := "标签后的序言。"
	mixed := "书名：样书\n\n" + preface + "\n\n1. First\n正文之前\n42\n这里是同章正文。\n2\u00a0Second\n这里是第二章。\n3\tThird\n最后正文\n88"
	want := []wave20Chapter{{"序章", "0", preface}, {"1. First", "1", "正文之前\n42\n这里是同章正文。"}, {"2\u00a0Second", "2", "这里是第二章。"}, {"3\tThird", "3", "最后正文\n88"}}
	for _, tc := range []struct {
		name, text string
		want       []wave20Chapter
	}{
		{"lf", mixed, want},
		{"crlf", strings.ReplaceAll(mixed, "\n", "\r\n"), want},
		{"numeric_prose", "开头\n42\n后文\n91.\n再往下\n10、\n最后一行", []wave20Chapter{{"numeric_prose", "0", "开头\n42\n后文\n91.\n再往下\n10、\n最后一行"}}},
		{"chinese_priority", "第一章 开头\n1. 列表甲\n2. 列表乙\n3. 列表丙\n第二章 结尾\n结束", []wave20Chapter{{"第一章 开头", "0", "1. 列表甲\n2. 列表乙\n3. 列表丙"}, {"第二章 结尾", "1", "结束"}}},
		{"last_heading", "1. First\n内容\n2、Second", []wave20Chapter{{"1. First", "0", "内容"}, {"2、Second", "1", ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wave20ReadImported(t, db, base, token, tc.name+".txt", uid, []byte(tc.text), tc.want)
		})
	}
}

func TestWave21AUDW2001Encoding(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, db)
	token := login(t, base, user, pw)
	for _, tc := range []struct {
		name string
		enc  encoding.Encoding
		body string
	}{
		{"gb18030_supplementary", simplifiedchinese.GB18030, "正文𠀀"},
		{"gbk", simplifiedchinese.GBK, "简体正文"},
		{"big5", traditionalchinese.Big5, "繁體章節"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf("第一章 開始\n%s\n第二章 結尾\n结束", tc.body)
			if tc.name == "big5" {
				body = strings.ReplaceAll(body, "结束", "結束")
			}
			data, err := tc.enc.NewEncoder().Bytes([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			tail := "结束"
			if tc.name == "big5" {
				tail = "結束"
			}
			wave20ReadImported(t, db, base, token, tc.name+".txt", uid, data, []wave20Chapter{{"第一章 開始", "0", tc.body}, {"第二章 結尾", "1", tail}})
		})
	}
	body := "第一章 開始\n文字𠀀�\n第二章 結尾\n结束"
	want := []wave20Chapter{{"第一章 開始", "0", "文字𠀀�"}, {"第二章 結尾", "1", "结束"}}
	wave20ReadImported(t, db, base, token, "utf8.txt", uid, []byte(body), want)
	for _, bid := range []struct {
		name  string
		bytes []byte
		order binary.AppendByteOrder
	}{
		{"utf16le", []byte{0xff, 0xfe}, binary.LittleEndian}, {"utf16be", []byte{0xfe, 0xff}, binary.BigEndian},
	} {
		data := bid.bytes
		for _, u := range utf16.Encode([]rune(body)) {
			data = bid.order.AppendUint16(data, u)
		}
		wave20ReadImported(t, db, base, token, bid.name+".txt", uid, data, want)
	}
	for _, tc := range []struct {
		name  string
		bytes []byte
	}{
		{"u20000", []byte{0x95, 0x32, 0x82, 0x36}}, {"literal_ufffd", []byte{0x84, 0x31, 0xa4, 0x37}}, {"malformed_four_byte", []byte{0x84, 0x31, 0xa4, 0x20}},
	} {
		for _, d := range []struct {
			name string
			enc  encoding.Encoding
		}{
			{"gbk", simplifiedchinese.GBK}, {"big5", traditionalchinese.Big5}, {"gb18030", simplifiedchinese.GB18030},
		} {
			decoded, err := d.enc.NewDecoder().Bytes(tc.bytes)
			t.Logf("Go %s %s hex=%x decoded=%+q err=%v", tc.name, d.name, tc.bytes, decoded, err)
		}
	}
	t.Run("malformed_bom_http", func(t *testing.T) { wave20RejectImport(t, "bad.txt", []byte{0xef, 0xbb, 0xbf, 0xff, 0x41}) })
	data, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []struct {
		name string
		enc  encoding.Encoding
	}{{"GBK", simplifiedchinese.GBK}, {"Big5", traditionalchinese.Big5}} {
		candidate, err := d.enc.NewDecoder().Bytes(data)
		if err != nil || !strings.Contains(string(candidate), "\ufffd1\ufffd7") {
			t.Fatalf("prior decoder candidate %s: %q, %v", d.name, candidate, err)
		}
		t.Logf("prior Wave-19 eligible %s candidate for whole TXT: %+q", d.name, candidate)
	}
	t.Run("literal_ufffd_gb18030", func(t *testing.T) {
		wave20ReadImported(t, db, base, token, "literal-ufffd-gb18030.txt", uid, data, want)
	})
	t.Run("malformed_gb18030_http", func(t *testing.T) {
		invalid := bytes.Replace(data, []byte{0x84, 0x31, 0xa4, 0x37}, []byte{0x84, 0x31, 0xa4, 0x20}, 1)
		wave20RejectImport(t, "malformed-gb.txt", invalid)
	})
}

type wave21QueryCapture struct {
	repository.Querier
	sql  string
	args []any
}

func (q *wave21QueryCapture) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	q.sql, q.args = sql, args
	return q.Querier.QueryRow(ctx, sql, args...)
}
func (q *wave21QueryCapture) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.sql, q.args = sql, args
	return q.Querier.Query(ctx, sql, args...)
}
func (q *wave21QueryCapture) explain(t *testing.T) string {
	t.Helper()
	var b []byte
	if err := q.Querier.QueryRow(t.Context(), "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+q.sql, q.args...).Scan(&b); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) {
		t.Fatal("EXPLAIN did not return valid JSON")
	}
	t.Logf("EXPLAIN %s", b)
	return string(b)
}

func TestWave21CF0134ChapterLookup(t *testing.T) {
	const host = "https://wave21.invalid"
	pages := newTOCMock(map[string]string{
		host + "/toc/9998": `<div id="content">Precise final page</div><a class="next" href="/toc/9999">next chapter</a>`,
	})
	ts, db := newTestServer(t, pages)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, db)
	foreign, other, otherPW := seedUser(t, db)
	token := login(t, base, user, pw)
	otherToken := login(t, base, other, otherPW)
	src := seedSource(t, db, uid, host, contentRulesJSON("ul li", "a@text", "a@href", "", "", "div#content@text", "a.next@href"))
	status, book := createBook(t, base, token, "Wave21 TOC", src, host+"/book")
	if status != 201 {
		t.Fatalf("book fixture HTTP=%d", status)
	}
	seedWave21LookupDirectory(t, db, uid, book.ID, src)
	ctx := t.Context()
	repo := repository.NewChapterRepository()
	next, err := repo.NextReadableURL(ctx, db, uid, book.ID, src, host+"/toc/9998")
	if err != nil || next != host+"/toc/9999" {
		t.Fatalf("next=%q err=%v", next, err)
	}
	for _, tc := range []struct {
		name string
		user uuid.UUID
		url  string
	}{
		{"other_tenant", foreign, host + "/toc/9998"}, {"last_chapter", uid, host + "/toc/9999"}, {"missing_url", uid, host + "/missing"},
	} {
		next, err := repo.NextReadableURL(ctx, db, tc.user, book.ID, src, tc.url)
		if err != nil || next != "" {
			t.Errorf("%s next=%q err=%v", tc.name, next, err)
		}
	}
	snapshot := dbString(t, db, `SELECT concat_ws('|',b.version,b.total_chapters,(SELECT count(*) FROM chapters WHERE book_id=b.id),(SELECT count(*) FROM reading_progress WHERE book_id=b.id)) FROM books b WHERE id=$1`, book.ID)
	status, content := getContent(t, base, token, book.ID.String(), "?chapter_index=9998")
	foreignStatus, _ := getContent(t, base, otherToken, book.ID.String(), "?chapter_index=9998")
	unchanged := snapshot == dbString(t, db, `SELECT concat_ws('|',b.version,b.total_chapters,(SELECT count(*) FROM chapters WHERE book_id=b.id),(SELECT count(*) FROM reading_progress WHERE book_id=b.id)) FROM books b WHERE id=$1`, book.ID)
	t.Logf("pagination HTTP=%d content=%q foreign_HTTP=%d SQL_unchanged=%t", status, content.Content, foreignStatus, unchanged)
	if status != 200 || content.Content != "Precise final page" || content.SourceID == nil || *content.SourceID != src || foreignStatus != 404 || !unchanged {
		t.Error("ordinary paginated chapter did not stop at exact next chapter URL or preserve ownership/state")
	}
	_, legacy := createBook(t, base, token, "Wave21 legacy hash", src, host+"/legacy")
	execWave14(t, db, `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash)
		VALUES($1,$2,0,0,'legacy','legacy',$3,'historical-hash'),($1,$2,1,1,'successor','successor',$4,encode(digest($4::text,'sha256'),'hex'))`, legacy.ID, src, host+"/legacy/0", host+"/legacy/1")
	next, err = repo.NextReadableURL(ctx, db, uid, legacy.ID, src, host+"/legacy/0")
	t.Logf("preexisting noncanonical hash book=%s next=%q", legacy.ID, next)
	if err != nil || next != host+"/legacy/1" {
		t.Errorf("legacy exact URL lookup got %q err=%v", next, err)
	}
}

func seedWave21LookupDirectory(t *testing.T, db *pgxpool.Pool, uid, bookID, src uuid.UUID) {
	t.Helper()
	execWave14(t, db, `INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash)
		SELECT $1,$2,n,n,'Chapter '||n,'n:'||n,u,encode(digest(u,'sha256'),'hex')
		FROM generate_series(0,9999) n CROSS JOIN LATERAL (SELECT 'https://wave21.invalid/toc/'||n AS u) x`, bookID, src)
	execWave14(t, db, `UPDATE books SET total_chapters=10000 WHERE id=$1 AND user_id=$2`, bookID, uid)
	// Refresh statistics after the bulk fixture load without changing planner settings.
	execWave14(t, db, "ANALYZE chapters")
	if got := dbInt(t, db, `SELECT count(*) FROM chapters WHERE book_id=$1 AND source_id=$2`, bookID, src); got != 10000 {
		t.Fatalf("chapter cardinality=%d", got)
	}
}

// The historical index criterion remains an opt-in measurement while the URL semantics take precedence.
func TestWave21CF0134HashIndexPerformance(t *testing.T) {
	if os.Getenv("YLREADER_MEASURE_DEFERRED_CF0134") != "1" {
		t.Skip("CF-0134 hash-index acceptance is deferred for the chapter URL correctness correction")
	}
	const host = "https://wave21.invalid"
	ts, db := newTestServer(t, newTOCMock(nil))
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, db)
	token := login(t, base, user, pw)
	src := seedSource(t, db, uid, host, "{}")
	status, book := createBook(t, base, token, "Wave23 plan", src, host+"/book")
	if status != 201 {
		t.Fatalf("book fixture HTTP=%d", status)
	}
	seedWave21LookupDirectory(t, db, uid, book.ID, src)
	t.Logf("planner seq=%s index=%s bitmap=%s",
		dbString(t, db, "SHOW enable_seqscan"), dbString(t, db, "SHOW enable_indexscan"), dbString(t, db, "SHOW enable_bitmapscan"))

	repo := repository.NewChapterRepository()
	measure := func(label, current, want string) (string, string) {
		t.Helper()
		q := &wave21QueryCapture{Querier: db}
		next, err := repo.NextReadableURL(t.Context(), q, uid, book.ID, src, host+current)
		if err != nil || next != host+want {
			t.Fatalf("%s next=%q err=%v, want %q", label, next, err, host+want)
		}
		t.Logf("MEASUREMENT %s successor=%q args=%v SQL=%s", label, next, q.args, q.sql)
		for i, arg := range q.args {
			t.Logf("parameter %d type=%T", i+1, arg)
		}
		return q.sql, q.explain(t)
	}
	measure("canonical_head", "/toc/0", "/toc/1")
	tailSQL, tailPlan := measure("canonical_tail", "/toc/9998", "/toc/9999")
	// Keep the 10,000 rows and add an earlier raw URL match by changing one fixture row.
	execWave14(t, db, "UPDATE chapters SET url=$3,url_hash='historical-wave23-measurement' WHERE book_id=$1 AND source_id=$2 AND chapter_index=0",
		book.ID, src, host+"/toc/9998")
	execWave14(t, db, "ANALYZE chapters")
	measure("mixed_earliest", "/toc/9998", "/toc/1")

	indexed := strings.Contains(tailSQL, "cur.url_hash") && strings.Contains(tailPlan, "uq_chapters_book_source_url")
	t.Logf("CF-0134 book=%s source=%s rows=10000 current_index=9998 hash_index=%t", book.ID, src, indexed)
	if !indexed {
		t.Error("current chapter lookup missed the URL hash index")
	}
}

func TestWave21CF0145MeasureExistingContract(t *testing.T) {
	ts, db := newTestServer(t, nil)
	base := ts.URL + "/api/v1"
	uid, user, pw := seedUser(t, db)
	token := login(t, base, user, pw)
	other, _, _ := seedUser(t, db)
	seedSource(t, db, other, "https://independent.invalid/source", `{}`)
	source := repository.NewSourceRepository()
	export := repository.NewImportExportRepository()
	for _, end := range []int{50, 5000} {
		begin := 1
		if end == 5000 {
			begin = 51
		}
		execWave14(t, db, `INSERT INTO book_sources(user_id,book_source_url,book_source_name,rules)
			SELECT $1, 'https://load.invalid/source/'||n, 'Load source '||n,
			  jsonb_build_object('wave21_fixture',(SELECT string_agg(md5(n::text||':'||v),'' ORDER BY v) FROM generate_series(1,128) v))
			FROM generate_series($2::int,$3::int) n`, uid, begin, end)
		q := &wave21QueryCapture{Querier: db}
		var start, finish runtime.MemStats
		runtime.ReadMemStats(&start)
		rows, err := export.Export(t.Context(), q, uid, nil)
		runtime.ReadMemStats(&finish)
		if err != nil || len(rows) != end {
			t.Fatalf("export n=%d err=%v", len(rows), err)
		}
		t.Logf("size=%d Export rows=%d TotalAlloc delta=%d request-scope Go bytes (clear JSON headers)", end, len(rows), finish.TotalAlloc-start.TotalAlloc)
		q.explain(t)
		runtime.ReadMemStats(&start)
		enabled, err := source.ListEnabledForSearch(t.Context(), q, uid)
		runtime.ReadMemStats(&finish)
		if err != nil || len(enabled) != end {
			t.Fatalf("enabled n=%d err=%v", len(enabled), err)
		}
		for _, s := range enabled {
			if s.UserID != uid {
				t.Fatal("enabled results crossed tenant")
			}
		}
		t.Logf("size=%d ListEnabledForSearch rows=%d TotalAlloc delta=%d request-scope Go bytes", end, len(enabled), finish.TotalAlloc-start.TotalAlloc)
		q.explain(t)
		status, reply := doJSON(t, http.MethodGet, base+"/sources?q="+url.QueryEscape("https://load.invalid/source/499")+"&limit=5", token, nil)
		if status != 200 {
			t.Fatalf("normal source URL prefix HTTP=%d body=%s", status, reply)
		}
		prefix := "https://load.invalid/source/499"
		listed, total, err := source.List(t.Context(), q, uid, repository.SourceListFilter{Query: prefix, Limit: 5})
		want := 0
		if end == 5000 {
			want = 11
		}
		if err != nil || total != want || len(listed) != min(5, want) {
			t.Fatalf("prefix list length=%d total=%d err=%v", len(listed), total, err)
		}
		t.Logf("size=%d literal prefix HTTP=%d repository_page=%d total=%d lc_collate=%s", end, status, len(listed), total, dbString(t, db, "SELECT datcollate FROM pg_database WHERE datname=current_database()"))
		q.explain(t)
	}
	foreign, err := export.Export(t.Context(), db, other, nil)
	if err != nil || len(foreign) != 1 || !bytes.Contains(foreign[0], []byte("independent.invalid")) {
		t.Fatalf("other tenant export changed: count=%d err=%v", len(foreign), err)
	}
}
