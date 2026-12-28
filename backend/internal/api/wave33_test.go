//go:build integration

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository/testutil"
	"yreader/backend/internal/service"
)

func w33Exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func w33Read(t *testing.T, db *pgxpool.Pool, sql string, args ...any) string {
	t.Helper()
	var value string
	if err := db.QueryRow(t.Context(), sql, args...).Scan(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func w33User(t *testing.T, db *pgxpool.Pool) uuid.UUID {
	t.Helper()
	id := uuid.New()
	w33Exec(t, db, "INSERT INTO users(id,username,password_hash) VALUES($1,$2,'synthetic')", id, "w33_"+id.String())
	return id
}

func w33HTTP(t *testing.T, user uuid.UUID, method, path, body string, serve http.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), ctxUserID, user))
	out := httptest.NewRecorder()
	serve(out, req)
	return out
}

func w33JSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func w33Status(t *testing.T, out *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var got ErrorResponse
	if code != "" {
		_ = json.Unmarshal(out.Body.Bytes(), &got)
	}
	t.Logf("HTTP=%d code=%s", out.Code, got.Error.Code)
	if out.Code != status || (code != "" && string(got.Error.Code) != code) {
		t.Errorf("HTTP=%d code=%s want=%d/%s", out.Code, got.Error.Code, status, code)
	}
}

func w33Rows(t *testing.T, db *pgxpool.Pool, table string, users ...uuid.UUID) string {
	t.Helper()
	return w33Read(t, db, "SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r)),'[]')::text FROM "+table+" r WHERE user_id=ANY($1)", users)
}

func w33Unchanged(t *testing.T, before, after string) {
	t.Helper()
	if before != after {
		t.Errorf("rows changed: before=%s after=%s", before, after)
	}
}

func TestWave33BookmarkBounds(t *testing.T) {
	db := testutil.TestPool(t)
	user := w33User(t, db)
	book := uuid.New()
	w33Exec(t, db, "INSERT INTO books(id,user_id,book_type,name) VALUES($1,$2,'online','fixture')", book, user)
	s := &Server{Bookmarks: service.NewBookmarkService(db, nil)}
	handler := func(w http.ResponseWriter, r *http.Request) { s.CreateBookmark(w, r, book) }
	for _, field := range []string{"excerpt", "note"} {
		for i, n := range []int{4095, 4096, 4097, 4095, 4096, 4097} {
			unit, label := "x", "ascii"
			if i >= 3 {
				unit, label = "😀", "unicode"
			}
			offset := i
			if field == "note" {
				offset += 10
			}
			t.Run(fmt.Sprintf("%s_%s_%d", field, label, n), func(t *testing.T) {
				before := w33Rows(t, db, "bookmarks", user)
				value := strings.Repeat(unit, n)
				body := w33JSON(t, map[string]any{"chapter_index": 0, "char_offset": offset, field: value})
				resp := w33HTTP(t, user, "POST", "/api/v1/books/"+book.String()+"/bookmarks", body, handler)
				if n > 4096 {
					w33Status(t, resp, 400, "validation_error")
					w33Unchanged(t, before, w33Rows(t, db, "bookmarks", user))
					return
				}
				w33Status(t, resp, 201, "")
				got := w33Read(t, db, "SELECT "+field+" FROM bookmarks WHERE user_id=$1 AND book_id=$2 AND char_offset=$3", user, book, offset)
				if got != value {
					t.Error("stored value changed")
				}
				t.Logf("stored field=%s book=%s offset=%d codepoints=%d bytes=%d exact=%t", field, book, offset, n, len(got), got == value)
			})
		}
	}
	t.Run("omitted_null_empty", func(t *testing.T) {
		out := w33HTTP(t, user, "POST", "/api/v1/books/"+book.String()+"/bookmarks", `{"chapter_index":0,"char_offset":99,"note":null}`, handler)
		w33Status(t, out, 201, "")
		if got := w33Read(t, db, "SELECT (excerpt IS NULL AND note IS NULL)::text FROM bookmarks WHERE book_id=$1 AND char_offset=99", book); got != "true" {
			t.Error(got)
		}
		out = w33HTTP(t, user, "POST", "/api/v1/books/"+book.String()+"/bookmarks", `{"chapter_index":0,"char_offset":100,"excerpt":"","note":""}`, handler)
		w33Status(t, out, 201, "")
		if got := w33Read(t, db, "SELECT (excerpt='' AND note='')::text FROM bookmarks WHERE book_id=$1 AND char_offset=100", book); got != "true" {
			t.Error(got)
		}
	})
}

func TestWave33SettingsNUL(t *testing.T) {
	db := testutil.TestPool(t)
	user, other := w33User(t, db), w33User(t, db)
	w33Exec(t, db, "INSERT INTO app_settings(user_id,key,value) VALUES($1,'a','1'),($1,'z','2'),($2,'z','3')", user, other)
	s := &Server{Settings: service.NewSettingsService(db, nil)}
	for _, fixture := range []struct{ name, body string }{
		{"nested_value", `{"a":99,"z":{"arr":["x\u0000y"]}}`},
		{"nested_key", `{"a":99,"z":{"x\u0000y":null}}`},
		{"duplicate_nested_key", `{"a":99,"z":{"x":"\u0000","x":"valid"}}`},
		{"unescaped_wire", "{\"a\":99,\"z\":\"x\x00y\"}"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			before := w33Rows(t, db, "app_settings", user, other)
			out := w33HTTP(t, user, "PATCH", "/api/v1/settings", fixture.body, s.PatchSettings)
			w33Status(t, out, 400, "validation_error")
			w33Unchanged(t, before, w33Rows(t, db, "app_settings", user, other))
		})
	}
	t.Run("literal_unicode_null", func(t *testing.T) {
		out := w33HTTP(t, user, "PATCH", "/api/v1/settings", `{"z":{"你好😀":"\\u0000"},"a":null,"empty":""}`, s.PatchSettings)
		w33Status(t, out, 200, "")
		got := w33Read(t, db, "SELECT value->>'你好😀' FROM app_settings WHERE user_id=$1 AND key='z'", user)
		if got != `\u0000` || w33Read(t, db, "SELECT count(*)::text FROM app_settings WHERE user_id=$1 AND key='a'", user) != "0" {
			t.Error("legal literal/null changed")
		}
		t.Logf("stored literal=%q tenant-other=%s", got, w33Rows(t, db, "app_settings", other))
	})
	t.Run("non_input_database_failure", func(t *testing.T) {
		cause := &errorCauseHolder{}
		r := httptest.NewRequest("PATCH", "/api/v1/settings", strings.NewReader(`{"z":1}`))
		ctx := context.WithValue(r.Context(), ctxUserID, uuid.New())
		r = r.WithContext(context.WithValue(ctx, ctxErrorCause, cause))
		out := httptest.NewRecorder()
		s.PatchSettings(out, r)
		w33Status(t, out, 500, "internal_error")
		if cause.cause != "postgres_error" || strings.Contains(out.Body.String(), "23503") {
			t.Error("database failure attribution or redaction changed")
		}
	})
}

func TestWave33ReplaceRuleNUL(t *testing.T) {
	db := testutil.TestPool(t)
	user, other := w33User(t, db), w33User(t, db)
	s := &Server{ReplaceRules: service.NewReplaceRuleService(db, nil)}
	row := func(uid uuid.UUID) uuid.UUID {
		out := w33HTTP(t, uid, "POST", "/api/v1/replace-rules", `{"name":"规则😀","pattern":"x","replacement":""}`, s.CreateReplaceRule)
		w33Status(t, out, 201, "")
		var rule ReplaceRule
		if err := json.Unmarshal(out.Body.Bytes(), &rule); err != nil || rule.Id == uuid.Nil {
			t.Fatal("rule not created")
		}
		return rule.Id
	}
	id := row(user)
	_ = row(other)
	for _, field := range []string{"name", "group_name", "pattern", "replacement"} {
		for _, method := range []string{"create", "update"} {
			t.Run(method+"_"+field, func(t *testing.T) {
				body := map[string]string{"name": "规则😀", "pattern": "x", "replacement": ""}
				body[field] = "x\x00y"
				before := w33Rows(t, db, "replace_rules", user, other)
				var out *httptest.ResponseRecorder
				if method == "create" {
					out = w33HTTP(t, user, "POST", "/api/v1/replace-rules", w33JSON(t, body), s.CreateReplaceRule)
				} else {
					out = w33HTTP(t, user, "PUT", "/api/v1/replace-rules/"+id.String(), w33JSON(t, body), func(w http.ResponseWriter, r *http.Request) { s.UpdateReplaceRule(w, r, id) })
				}
				w33Status(t, out, 400, "validation_error")
				w33Unchanged(t, before, w33Rows(t, db, "replace_rules", user, other))
			})
		}
	}
	t.Run("literal_unicode", func(t *testing.T) {
		body := w33JSON(t, map[string]string{"name": "规则😀", "pattern": "x", "replacement": `\u0000`})
		out := w33HTTP(t, user, "PUT", "/api/v1/replace-rules/"+id.String(), body, func(w http.ResponseWriter, r *http.Request) { s.UpdateReplaceRule(w, r, id) })
		w33Status(t, out, 200, "")
		got := w33Read(t, db, "SELECT replacement FROM replace_rules WHERE id=$1 AND user_id=$2", id, user)
		if got != `\u0000` {
			t.Errorf("literal stored=%q", got)
		}
	})
}

func w33Source(t *testing.T, db *pgxpool.Pool, user uuid.UUID, host string, enabled bool, rules string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	w33Exec(t, db, "INSERT INTO book_sources(id,user_id,book_source_url,book_source_name,enabled,rules) VALUES($1,$2,$3,$4,$5,$6::jsonb)", id, user, "https://"+host+".invalid", host, enabled, rules)
	return id
}

func TestWave33SourceNUL(t *testing.T) {
	db := testutil.TestPool(t)
	user, other := w33User(t, db), w33User(t, db)
	id := w33Source(t, db, user, "seed", true, "{}")
	_ = w33Source(t, db, other, "other", true, "{}")
	w33Exec(t, db, "UPDATE book_sources SET failure_count=7,last_checked_at='2026-01-02T03:04:05Z' WHERE id=$1", id)
	version := w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id)
	s := &Server{Sources: service.NewSourceService(db)}
	create := func(w http.ResponseWriter, r *http.Request) { s.CreateSource(w, r, CreateSourceParams{}) }
	update := func(w http.ResponseWriter, r *http.Request) { s.UpdateSource(w, r, id) }
	for _, fixture := range []struct{ name, spec string }{
		{"text", `"book_source_name":"x\u0000y"`},
		{"optional", `"login_check_js":"x\u0000y"`},
		{"rules", `"rules":{"custom":{"nested\u0000":"x"}}`},
		{"header", `"header":{"X-Fixture":"x\u0000y"}`},
	} {
		t.Run("create_"+fixture.name, func(t *testing.T) {
			before := w33Rows(t, db, "book_sources", user, other)
			body := `{"book_source_url":"https://new.invalid",` + fixture.spec + "}"
			out := w33HTTP(t, user, "POST", "/api/v1/sources", body, create)
			w33Status(t, out, 400, "validation_error")
			w33Unchanged(t, before, w33Rows(t, db, "book_sources", user, other))
		})
		t.Run("update_"+fixture.name, func(t *testing.T) {
			before := w33Rows(t, db, "book_sources", user, other)
			body := `{"version":` + version + "," + fixture.spec + "}"
			out := w33HTTP(t, user, "PUT", "/api/v1/sources/"+id.String(), body, update)
			w33Status(t, out, 400, "validation_error")
			w33Unchanged(t, before, w33Rows(t, db, "book_sources", user, other))
		})
	}
	t.Run("literal_unicode", func(t *testing.T) {
		current := w33Read(t, db, "SELECT version::text FROM book_sources WHERE id=$1", id)
		body := `{"version":` + current + `,"book_source_name":"合法😀","charset":null,"rules":{"custom":"\\u0000"}}`
		out := w33HTTP(t, user, "PUT", "/api/v1/sources/"+id.String(), body, update)
		w33Status(t, out, 200, "")
		got := w33Read(t, db, "SELECT concat_ws('|',book_source_name,rules->>'custom',failure_count,(last_checked_at='2026-01-02T03:04:05Z'::timestamptz)::text) FROM book_sources WHERE id=$1 AND user_id=$2", id, user)
		t.Logf("read-back source=%s %s", id, got)
		if got != `合法😀|\u0000|7|true` {
			t.Error("stored source or health changed")
		}
	})
}

func TestWave33FirstSwitchTimestamp(t *testing.T) {
	db := testutil.TestPool(t)
	user, other := w33User(t, db), w33User(t, db)
	a := w33Source(t, db, user, "old", true, "{}")
	b := w33Source(t, db, user, "next", true, "{}")
	foreign := w33Source(t, db, other, "foreign", true, "{}")
	book := uuid.New()
	w33Exec(t, db, "INSERT INTO books(id,user_id,book_type,name,active_source_id,active_book_url,total_chapters) VALUES($1,$2,'online','fixture',$3,'https://old.invalid/book',1)", book, user, a)
	mapping := uuid.New()
	w33Exec(t, db, "INSERT INTO book_source_mappings(book_id,source_id,book_url,sync_status) VALUES($1,$2,'https://old.invalid/book','active')", book, a)
	w33Exec(t, db, "INSERT INTO book_source_mappings(id,book_id,source_id,book_url,sync_status) VALUES($1,$2,$3,'https://next.invalid/book','pending')", mapping, book, b)
	for _, src := range []uuid.UUID{a, b} {
		w33Exec(t, db, "INSERT INTO chapters(book_id,source_id,chapter_index,sort_order,title,normalized_title,url,url_hash) VALUES($1,$2,0,0,'First','first','https://fixture.invalid/chapter',repeat('a',64))", book, src)
	}
	w33Exec(t, db, "UPDATE book_source_mappings SET last_synced_at=now() WHERE id=$1", mapping)
	// The original source also has a completed catalogue and is the later return target.
	w33Exec(t, db, "UPDATE book_source_mappings SET last_synced_at=now() WHERE book_id=$1 AND source_id=$2 AND book_url=$3", book, a, "https://old.invalid/book")
	s := &Server{Mapping: service.NewMappingService(db)}
	switchTo := func(t *testing.T, uid, src uuid.UUID, dry bool) *httptest.ResponseRecorder {
		body := w33JSON(t, map[string]any{"source_id": src, "dry_run": dry})
		return w33HTTP(t, uid, "POST", "/api/v1/books/"+book.String()+"/switch-source", body, func(w http.ResponseWriter, r *http.Request) { s.SwitchSource(w, r, book) })
	}
	checkNoRows := func(t *testing.T) {
		t.Helper()
		got := w33Read(t, db, "SELECT concat_ws('|',active_source_id,(SELECT count(*) FROM reading_progress WHERE book_id=$1),(SELECT sync_status::text FROM book_source_mappings WHERE id=$2)) FROM books WHERE id=$1", book, mapping)
		if got != a.String()+"|0|pending" {
			t.Errorf("preview or failure changed rows: %s", got)
		}
		t.Logf("book=%s mapping=%s read-back=%s", book, mapping, got)
	}
	t.Run("preview_and_invalid", func(t *testing.T) {
		w33Status(t, switchTo(t, user, b, true), 200, "")
		checkNoRows(t)
		w33Status(t, switchTo(t, user, foreign, false), 400, "validation_error")
		w33Status(t, switchTo(t, other, b, false), 404, "not_found")
		checkNoRows(t)
	})
	t.Run("initial", func(t *testing.T) {
		before := time.Now().UTC().Truncate(time.Microsecond)
		out := switchTo(t, user, b, false)
		w33Status(t, out, 200, "")
		after := time.Now().UTC().Add(time.Microsecond)
		var source, pid, mid uuid.UUID
		var ts time.Time
		var idx, version int
		err := db.QueryRow(t.Context(), `SELECT b.active_source_id,p.id,m.id,p.chapter_index,p.version,p.client_updated_at FROM books b JOIN reading_progress p ON p.book_id=b.id AND p.user_id=b.user_id JOIN book_source_mappings m ON m.book_id=b.id AND m.source_id=b.active_source_id AND m.sync_status='active' WHERE b.id=$1 AND b.user_id=$2`, book, user).Scan(&source, &pid, &mid, &idx, &version, &ts)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("user=%s book=%s source=%s progress=%s mapping=%s idx=%d version=%d ts=%s window=[%s,%s]", user, book, source, pid, mid, idx, version, ts.UTC().Format(time.RFC3339Nano), before.Format(time.RFC3339Nano), after.Format(time.RFC3339Nano))
		if source != b || pid == uuid.Nil || mid != mapping || idx != 0 || version != 2 || ts.IsZero() || ts.Before(before) || ts.After(after) {
			t.Error("initial reading progress must have the persisted UTC timestamp in the observed request interval")
		}
	})
	t.Run("existing", func(t *testing.T) {
		w33Exec(t, db, "UPDATE reading_progress SET client_updated_at='2026-01-02T03:04:05Z' WHERE user_id=$1 AND book_id=$2", user, book)
		before := w33Read(t, db, "SELECT id::text FROM reading_progress WHERE user_id=$1 AND book_id=$2", user, book)
		w33Status(t, switchTo(t, user, a, false), 200, "")
		got := w33Read(t, db, "SELECT concat_ws('|',p.id,p.version,(p.client_updated_at='2026-01-02T03:04:05Z'::timestamptz)::text,b.active_source_id) FROM reading_progress p JOIN books b ON b.id=p.book_id WHERE p.user_id=$1 AND p.book_id=$2", user, book)
		t.Logf("existing read-back=%s", got)
		if got != before+"|3|true|"+a.String() {
			t.Error("existing timestamp or identity changed")
		}
	})
}

type w33SearchFetcher struct {
	mu      sync.Mutex
	targets []string
}

func (f *w33SearchFetcher) Get(_ context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets = append(f.targets, target)
	if strings.HasPrefix(target, "https://success.invalid/") {
		return &fetcher.Response{StatusCode: 200, FinalURL: target, Body: []byte(`<article><a href="/book">Fixture</a></article>`)}, nil
	}
	return nil, errors.Join(fetcher.ErrUpstreamError, errors.New("synthetic private detail"))
}

func TestWave33SearchFailures(t *testing.T) {
	db := testutil.TestPool(t)
	user, other := w33User(t, db), w33User(t, db)
	rules := `{"searchUrl":"/search","ruleSearch":{"bookList":"article","name":"a@text","bookUrl":"a@href"}}`
	success := w33Source(t, db, user, "success", true, rules)
	disabled := w33Source(t, db, user, "disabled", false, rules)
	foreign := w33Source(t, db, other, "foreign", true, rules)
	upstream := w33Source(t, db, user, "upstream", true, rules)
	missing := uuid.New()
	ids := []uuid.UUID{success, disabled, foreign, missing, upstream, disabled}
	health := func(t *testing.T) string {
		return w33Read(t, db, "SELECT jsonb_agg(to_jsonb(r) ORDER BY id)::text FROM book_sources r WHERE id=ANY($1)", []uuid.UUID{disabled, foreign})
	}
	for _, mode := range []string{"json", "ndjson"} {
		t.Run(mode, func(t *testing.T) {
			before := health(t)
			f := &w33SearchFetcher{}
			s := &Server{Search: service.NewSearchService(db, f, nil)}
			scan := true
			r := httptest.NewRequest("GET", "/api/v1/search?keyword=fixture", nil)
			r = r.WithContext(context.WithValue(r.Context(), ctxUserID, user))
			if mode == "ndjson" {
				r.Header.Set("Accept", "application/x-ndjson")
			}
			out := httptest.NewRecorder()
			s.SearchBooks(out, r, SearchBooksParams{Keyword: "fixture", SourceIds: &ids, Scan: &scan})
			var result SearchResponse
			if mode == "json" {
				if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
			} else {
				var groups, probes, done int
				lines := strings.Split(strings.TrimSpace(out.Body.String()), "\n")
				for i, line := range lines {
					var ev searchEvent
					if err := json.Unmarshal([]byte(line), &ev); err != nil {
						t.Fatal(err)
					}
					switch ev.Type {
					case "group":
						if ev.Group == nil || ev.Group.SourceId != success {
							t.Error("group changed")
						}
						groups++
					case "probe":
						if ev.Searched < 1 {
							t.Error("probe changed")
						}
						probes++
					case "done":
						if ev.Result == nil || i != len(lines)-1 {
							t.Fatal("done missing or misplaced")
						}
						result = *ev.Result
						done++
					default:
						t.Errorf("unexpected frame %q", ev.Type)
					}
				}
				t.Logf("NDJSON group=%d probe=%d done=%d content-type=%s", groups, probes, done, out.Header().Get("Content-Type"))
				if groups != 1 || probes < 1 || done != 1 || out.Header().Get("Content-Type") != "application/x-ndjson" {
					t.Error("stream contract changed")
				}
			}
			w33Status(t, out, 200, "")
			want := map[uuid.UUID]string{disabled: "source_disabled", foreign: "not_found", missing: "not_found", upstream: "source_request_failed"}
			if len(result.Groups) != 1 || result.Groups[0].SourceId != success || result.Total != 1 || len(result.Failures) != len(want) {
				t.Errorf("unexpected search response %+v", result)
			}
			for _, failure := range result.Failures {
				t.Logf("local failure id=%s code=%s message=%s", failure.SourceId, failure.Code, failure.Message)
				if want[failure.SourceId] != failure.Code || messageForCode(want[failure.SourceId]) != failure.Message {
					t.Errorf("incorrect local classification: %+v", failure)
				}
				delete(want, failure.SourceId)
			}
			if len(want) != 0 || len(f.targets) != 2 || strings.Contains(out.Body.String(), "synthetic private detail") {
				t.Errorf("incomplete/misrouted results, fetch calls=%v", f.targets)
			}
			for _, target := range f.targets {
				if !strings.HasPrefix(target, "https://success.invalid/") && !strings.HasPrefix(target, "https://upstream.invalid/") {
					t.Errorf("unexpected fetch %q", target)
				}
			}
			w33Unchanged(t, before, health(t))
			if got := w33Read(t, db, "SELECT count(*)::text FROM source_failures WHERE source_id=ANY($1)", []uuid.UUID{disabled, foreign, missing}); got != "0" {
				t.Errorf("unexpected health failure rows: %s", got)
			}
			t.Log("no health failure rows for missing, invisible and disabled sources")

		})
	}
}

func TestWave33LocalImportMetadataBounds(t *testing.T) {
	db := testutil.TestPool(t)
	for _, field := range []struct {
		name string
		max  int
	}{{"title", 512}, {"author", 128}} {
		for _, alphabet := range []struct{ name, unit string }{{"ascii", "x"}, {"unicode", "😀"}} {
			for _, n := range []int{field.max - 1, field.max, field.max + 1} {
				t.Run(fmt.Sprintf("%s_%s_%d", field.name, alphabet.name, n), func(t *testing.T) {
					user := w33User(t, db)
					value := strings.Repeat(alphabet.unit, n)
					title, author := "Fixture title", "Fixture author"
					if field.name == "title" {
						title = value
					} else {
						author = value
					}
					storeDir := t.TempDir()
					store, e := storage.NewLocalFS(storeDir)
					if e != nil {
						t.Fatal(e)
					}
					logger := slog.New(slog.NewTextHandler(io.Discard, nil))
					s := &Server{Import: service.NewImportService(db, store, logger), importTimeout: 10 * time.Second}
					params := ImportLocalBookParams{Filename: "fixture.txt", Title: &title, Author: &author}
					const sample = "第一章 并发\n并发正文内容首尾完整。"
					out := w33HTTP(t, user, "POST", "/api/v1/books/import", sample, func(w http.ResponseWriter, r *http.Request) {
						r.Header.Set("Content-Type", "application/octet-stream")
						s.ImportLocalBook(w, r, params)
					})
					if n > field.max {
						w33Status(t, out, 400, "validation_error")
						w33Unchanged(t, "[]", w33Rows(t, db, "books", user))
						w33Unchanged(t, "[]", w33Rows(t, db, "book_sources", user))
						files, err := os.ReadDir(storeDir)
						if err != nil || len(files) > 0 {
							t.Errorf("storage side effect: entries=%d err=%v", len(files), err)
						}
						return
					}
					w33Status(t, out, 201, "")
					column := field.name
					if column == "title" {
						column = "name"
					}
					got := w33Read(t, db, "SELECT "+column+" FROM books WHERE user_id=$1 AND book_type='local'", user)
					if got != value {
						t.Error("stored metadata changed")
					}
					t.Logf("user=%s field=%s codepoints=%d bytes=%d exact=%t", user, field.name, n, len(got), got == value)
				})
			}
		}
	}
	t.Run("omitted_empty_fallback", func(t *testing.T) {
		user := w33User(t, db)
		store, err := storage.NewLocalFS(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		s := &Server{Import: service.NewImportService(db, store, logger), importTimeout: 10 * time.Second}
		empty := ""
		params := ImportLocalBookParams{Filename: "fixture.txt", Author: &empty}
		out := w33HTTP(t, user, "POST", "/api/v1/books/import", "第一章 并发\n并发正文内容首尾完整。", func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Content-Type", "application/octet-stream")
			s.ImportLocalBook(w, r, params)
		})
		w33Status(t, out, 201, "")
		got := w33Read(t, db, "SELECT name||'|'||author FROM books WHERE user_id=$1", user)
		t.Logf("default metadata read-back=%q", got)
		if got != "fixture|" {
			t.Error("filename/author fallback changed")
		}
	})
}
