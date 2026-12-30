package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/pkg/cache"
	"yreader/backend/internal/repository"
)

type wave08Fetcher func(context.Context, string) (*fetcher.Response, error)

func (f wave08Fetcher) Get(ctx context.Context, target string, _ http.Header) (*fetcher.Response, error) {
	return f(ctx, target)
}

type wave08Rows struct {
	pgx.Rows
	next, total int
	scan        func(...any) error
	raw         [][]byte
}

func (r *wave08Rows) Next() bool {
	r.next++
	return r.next <= r.total
}

func (r *wave08Rows) Scan(dest ...any) error { return r.scan(dest...) }
func (r *wave08Rows) Close()                 {}
func (r *wave08Rows) Err() error             { return nil }
func (r *wave08Rows) RawValues() [][]byte    { return r.raw }

type wave08DB struct {
	pgx.Tx
	t                  *testing.T
	user, book, active uuid.UUID
	bookType           repository.BookType
	activeURL          string
	src                repository.BookSource
	indexes            []int32
	beginErr           error
	begins, commits    int
	overrideWrites     int
	overridePreflight  int
	overrideLocked     int
	jobResult          map[string]any
	jobClaim           repository.JobClaim
	locked             bool
	ruleQueries        []string
}

func wave08Store(t *testing.T) *wave08DB {
	t.Helper()
	db := &wave08DB{t: t, user: uuid.New(), book: uuid.New(), active: uuid.New(),
		bookType: repository.BookTypeOnline, activeURL: "https://fixture.invalid/toc", indexes: []int32{0}}
	db.src = repository.BookSource{ID: db.active, UserID: db.user, BookSourceURL: "https://fixture.invalid",
		Enabled: true, Version: 3, Rules: json.RawMessage(`{"ruleToc":{"chapterList":"li","chapterName":"a@text","chapterUrl":"a@href"}}`)}
	return db
}

func (db *wave08DB) Begin(context.Context) (pgx.Tx, error) {
	db.begins++
	if db.beginErr != nil {
		return nil, db.beginErr
	}
	return db, nil
}

func (db *wave08DB) Commit(context.Context) error   { db.commits++; return nil }
func (db *wave08DB) Rollback(context.Context) error { return nil }

func (db *wave08DB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if db.jobClaim.ID != uuid.Nil && sql == "SELECT set_config('statement_timeout', $1, true)" {
		return pgconn.NewCommandTag("SELECT 1"), nil
	}
	if strings.Contains(sql, "UPDATE jobs SET status = 'succeeded'") {
		if len(args) != 5 || args[0] != db.jobClaim.ID || args[3] != db.jobClaim.WorkerID || args[4] != db.jobClaim.Attempts {
			db.t.Fatalf("completion did not carry the exact claim: %v", args)
		}
		return pgconn.NewCommandTag("UPDATE 1"), json.Unmarshal(args[2].([]byte), &db.jobResult)
	}
	db.t.Fatalf("unexpected statement %s", sql)
	return pgconn.CommandTag{}, nil
}

func (db *wave08DB) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "FROM replace_rules"):
		db.ruleQueries = append(db.ruleQueries, sql)
		return &wave08Rows{}, nil
	case strings.Contains(sql, "LEFT JOIN chapter_source_overrides"):
		// The joined freshness column precedes the chapter data. RawValues
		// distinguishes a present chapter from a stamp-only result.
		return &wave08Rows{total: 1, raw: [][]byte{nil, {1}}, scan: func(d ...any) error {
			*d[6].(*string) = "Stored chapter"
			return nil
		}}, nil
	case strings.Contains(sql, "FROM chapters c") && strings.Contains(sql, "ORDER BY c.sort_order"):
		return &wave08Rows{}, nil
	default:
		db.t.Fatalf("unexpected query %s", sql)
		return nil, nil
	}
}

func (db *wave08DB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	notFound := legacyMatchRow(func(...any) error { return pgx.ErrNoRows })
	switch {
	case strings.Contains(sql, "SELECT status FROM jobs"):
		if len(args) != 3 || args[0] != db.jobClaim.ID || args[1] != db.jobClaim.WorkerID || args[2] != db.jobClaim.Attempts {
			db.t.Fatalf("probe did not check the exact running claim: %v", args)
		}
		return legacyMatchRow(func(d ...any) error { *d[0].(*string) = "running"; return nil })
	case strings.Contains(sql, "FROM books WHERE") && strings.Contains(sql, "FOR UPDATE"):
		db.locked = true
		return legacyMatchRow(func(d ...any) error { *d[0].(*uuid.UUID) = db.book; return nil })
	case strings.Contains(sql, "FROM books WHERE"):
		return legacyMatchRow(func(d ...any) error {
			*d[0].(*uuid.UUID), *d[1].(*uuid.UUID), *d[2].(*repository.BookType) = db.book, db.user, db.bookType
			*d[13].(**uuid.UUID), *d[14].(**string) = &db.active, &db.activeURL
			if strings.Contains(sql, "LEFT JOIN reading_progress") {
				*d[19].(*int64), *d[24].(*int32), *d[25].(*int32) = 3, 2, 17
			}
			return nil
		})
	case strings.Contains(sql, "FROM book_sources WHERE") && strings.Contains(sql, "FOR SHARE"):
		return legacyMatchRow(func(d ...any) error {
			*d[0].(*int64), *d[1].(*bool) = db.src.Version, true
			return nil
		})
	case strings.Contains(sql, "FROM book_sources WHERE"):
		return legacyMatchRow(func(d ...any) error {
			*d[0].(*uuid.UUID), *d[1].(*uuid.UUID), *d[2].(*string) = db.src.ID, db.user, db.src.BookSourceURL
			*d[6].(*bool), *d[10].(**string), *d[15].(*json.RawMessage), *d[19].(*int64) = db.src.Enabled, db.src.Charset, db.src.Rules, db.src.Version
			return nil
		})
	case strings.Contains(sql, "FROM book_source_mappings"):
		return notFound
	case strings.Contains(sql, "SELECT count(*) FROM chapters"):
		return legacyMatchRow(func(d ...any) error { *d[0].(*int) = len(db.indexes); return nil })
	case strings.Contains(sql, "SELECT COALESCE((") && strings.Contains(sql, "FROM chapters"):
		return legacyMatchRow(func(d ...any) error { *d[0].(*string) = ""; return nil })
	case strings.Contains(sql, "AND c.chapter_index = $4"):
		if args[0] != db.user || args[1] != db.book || args[2] != db.active {
			db.t.Fatal("override read did not validate the scoped active catalogue")
		}
		if db.locked {
			db.overrideLocked++
		} else {
			if db.begins != 0 {
				db.t.Fatal("override recheck ran without the book lock")
			}
			db.overridePreflight++
		}
		index := args[3].(int32)
		if !slices.Contains(db.indexes, index) {
			return notFound
		}
		return legacyMatchRow(func(d ...any) error { *d[3].(**int32) = &index; return nil })
	case strings.Contains(sql, "INSERT INTO chapter_source_overrides"):
		if !db.locked || db.overrideLocked != 1 {
			db.t.Fatal("override persistence must follow the locked catalogue recheck")
		}
		db.overrideWrites++
		return legacyMatchRow(func(d ...any) error {
			*d[0].(*uuid.UUID), *d[1].(*repository.OverrideStatus) = uuid.New(), repository.OverrideStatusActive
			return nil
		})
	default:
		db.t.Fatalf("unexpected row query %s", sql)
		return notFound
	}
}

func TestWave08ComplexContentCache(t *testing.T) {
	for _, kind := range []string{"two_pages", "empty_next", "duplicate", "second_page_error"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const start = "https://fixture.invalid/chapter/first"
				const second = "https://fixture.invalid/chapter/second"
				var calls []string
				ft := wave08Fetcher(func(_ context.Context, url string) (*fetcher.Response, error) {
					calls = append(calls, url)
					switch url {
					case start:
						link := `<a rel="next" href="/chapter/second?x=1">next</a>`
						if kind == "empty_next" {
							link = ""
						}
						if kind == "duplicate" {
							link = `<a rel="next" href="/chapter/first?x=1">next</a>`
						}
						return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte("<p>first</p><p>middle</p>" + link)}, nil
					case second:
						if kind == "second_page_error" {
							return &fetcher.Response{StatusCode: 503}, nil
						}
						return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte("<p>last</p>")}, nil
					default:
						t.Fatalf("unexpected page %q", url)
						return nil, nil
					}
				})
				db := wave08Store(t)
				db.src.Rules = json.RawMessage(`{"ruleContent":{"content":"p@text","nextContentUrl":"a.next@href||a[rel=next]@href##\\?.*##<js>result</js>"}}`)
				index := int32(0)
				c := cache.NewMemory()
				s := NewContentService(nil, ft, sandbox.New(sandbox.Config{}, nil), c, nil, nil)
				s.pool = db
				err := s.WarmChapterForSource(t.Context(), db.user, db.book, &db.src, &repository.Chapter{URL: start, ChapterIndex: &index})
				key := fmt.Sprintf("%s:%s:%s:0", contentCachePrefix, db.book, db.src.ID)
				raw, cacheErr := c.Get(t.Context(), key)
				wantPages := []string{start}
				if kind == "two_pages" || kind == "second_page_error" {
					wantPages = append(wantPages, second)
				}
				if !slices.Equal(calls, wantPages) {
					t.Fatalf("requests=%q want=%q", calls, wantPages)
				}
				switch kind {
				case "duplicate", "second_page_error":
					want := sandbox.ErrRuleExecution
					if kind == "second_page_error" {
						want = fetcher.ErrUpstreamError
					}
					if !errors.Is(err, want) || !errors.Is(cacheErr, cache.ErrMiss) {
						t.Fatalf("error=%v want=%v cacheErr=%v", err, want, cacheErr)
					}
				default:
					want := "first\nmiddle"
					if kind == "two_pages" {
						want += "\nlast"
					}
					var payload cachedPayload
					if err != nil || cacheErr != nil || json.Unmarshal(raw, &payload) != nil || payload.Content != want {
						t.Fatalf("error=%v cacheErr=%v cached text=%q want=%q", err, cacheErr, payload.Content, want)
					}
					t.Logf("requests=%d cached complete content=%q", len(calls), payload.Content)
				}
			})
		})
	}
}

func TestWave08LocalTOCRefresh(t *testing.T) {
	for _, local := range []bool{true, false} {
		t.Run(fmt.Sprint(local), func(t *testing.T) {
			db := wave08Store(t)
			if local {
				db.bookType = repository.BookTypeLocal
				db.src.Rules = json.RawMessage(`{}`)
			}
			calls := 0
			f := wave08Fetcher(func(_ context.Context, url string) (*fetcher.Response, error) {
				calls++
				return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte(tocCompletePage("Online", ""))}, nil
			})
			health := &stubHealthStore{}
			s := NewTOCService(nil, f, nil).WithHealth(NewSourceHealthServiceWithStore(health, nil))
			s.pool = db
			stop := errors.New("stop after successful fetch before persistence")
			db.beginErr = stop
			got, err := s.GetChapters(t.Context(), db.user, db.book, nil, true)
			if local {
				if err != nil || got == nil || len(got.Items) != 1 || got.Items[0].Title != "Stored chapter" ||
					calls != 0 || db.begins != 0 || health.failureCalls != 0 || health.successCalls != 0 {
					t.Fatalf("local view=%+v err=%v calls=%d begins=%d health=%+v", got, err, calls, db.begins, health)
				}
			} else if !errors.Is(err, stop) || calls != 1 || db.begins != 1 || health.failureCalls != 0 {
				t.Fatalf("online refresh err=%v calls=%d begins=%d health=%+v", err, calls, db.begins, health)
			}
		})
	}
}

func TestWave08OverrideIndex(t *testing.T) {
	for _, tc := range []struct {
		name    string
		indexes []int32
		index   int32
		valid   bool
	}{
		{"empty", nil, 0, false},
		{"first", []int32{0, 1}, 0, true},
		{"last", []int32{0, 1}, 1, true},
		{"past_end", []int32{0, 1}, 2, false},
		{"hole", []int32{0, 2}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := wave08Store(t)
			db.indexes, db.src.ID = tc.indexes, uuid.New()
			db.src.Rules = json.RawMessage(`{"ruleContent":{"content":"p@text"}}`)
			ft := wave08Fetcher(func(_ context.Context, url string) (*fetcher.Response, error) {
				return &fetcher.Response{StatusCode: 200, FinalURL: url, Body: []byte("<p>Override preview</p>")}, nil
			})
			c := cache.NewMemory()
			content := NewContentService(nil, ft, nil, c, nil, nil)
			content.pool = db
			s := NewOverrideService(nil).WithContent(content)
			s.pool = db
			got, src, preview, err := s.SetWithPreview(t.Context(), db.user, db.book, tc.index, "https://fixture.invalid/override", &db.src.ID)
			_, cacheErr := c.Get(t.Context(), fmt.Sprintf("%s:%s:%s:%d", contentCachePrefix, db.book, db.src.ID, tc.index))
			if tc.valid {
				if err != nil || got == nil || src == nil || preview != "Override preview" || cacheErr != nil || got.ChapterIndex != tc.index || got.Status != repository.OverrideStatusActive || db.overrideWrites != 1 || db.commits != 1 {
					t.Fatalf("covered=%+v source=%v preview=%q err=%v cacheErr=%v writes=%d commits=%d", got, src != nil, preview, err, cacheErr, db.overrideWrites, db.commits)
				}
			} else if !errors.Is(err, repository.ErrInvalidArgument) || got != nil || !errors.Is(cacheErr, cache.ErrMiss) || db.overrideWrites != 0 || db.commits != 0 {
				t.Fatalf("invalid index got=%+v error=%v cacheErr=%v writes=%d commits=%d", got, err, cacheErr, db.overrideWrites, db.commits)
			}
		})
	}
}

func TestWave08ReplaceOrder(t *testing.T) {
	db := wave08Store(t)
	repo := repository.NewReplaceRuleRepository()
	if _, err := repo.List(t.Context(), db, db.user, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListEnabledForContent(t.Context(), db, db.user); err != nil {
		t.Fatal(err)
	}
	if len(db.ruleQueries) != 2 {
		t.Fatalf("rule queries=%d", len(db.ruleQueries))
	}
	for _, query := range db.ruleQueries {
		if !strings.Contains(query, "ORDER BY order_index ASC, id ASC") {
			t.Fatalf("ordering differs from content execution: %q", strings.Join(strings.Fields(query), " "))
		}
	}
}

func TestWave08HTTPStatusClassification(t *testing.T) {
	stop := errors.New("stop after successful TOC fetch before persistence")
	network := fmt.Errorf("%w: fixture disconnect", fetcher.ErrUpstreamError)
	for _, path := range []string{"toc", "content", "probe"} {
		t.Run(path, func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				status int
				cause  error
				kind   string
			}{
				{"unauthorized", 401, nil, repository.FailureKindAuth},
				{"forbidden", 403, nil, repository.FailureKindAuth},
				{"upstream", 503, nil, repository.FailureKindNetwork},
				{"network", 0, network, repository.FailureKindNetwork},
				{"canceled", 0, context.Canceled, ""},
				{"success", 200, nil, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					db := wave08Store(t)
					db.beginErr = stop
					record := &stubHealthStore{}
					health := NewSourceHealthServiceWithStore(record, nil)
					calls := 0
					f := wave08Fetcher(func(_ context.Context, url string) (*fetcher.Response, error) {
						calls++
						if tc.cause != nil {
							return nil, tc.cause
						}
						return &fetcher.Response{StatusCode: tc.status, FinalURL: url, Body: []byte(tocCompletePage("Chapter", "") + "<p>Body</p>")}, nil
					})
					content := NewContentService(nil, f, nil, cache.NewMemory(), nil, nil).WithHealth(health)
					content.pool = db
					var err error
					switch path {
					case "toc":
						toc := NewTOCService(nil, f, nil).WithHealth(health)
						toc.pool = db
						_, err = toc.GetChapters(t.Context(), db.user, db.book, nil, true)
					case "content":
						db.src.Rules = json.RawMessage(`{"ruleContent":{"content":"p@text"}}`)
						index := int32(0)
						err = content.WarmChapterForSource(t.Context(), db.user, db.book, &db.src, &repository.Chapter{URL: db.activeURL, ChapterIndex: &index})
					case "probe":
						jobs := NewJobService(nil, content, nil, nil).WithHealth(health)
						jobs.pool = db
						payload, marshalErr := json.Marshal(map[string]string{"source_id": db.src.ID.String()})
						if marshalErr != nil {
							t.Fatal(marshalErr)
						}
						// Only the TOC/content fixtures use a failed Begin to stop before persistence.
						db.beginErr = nil
						wp := NewWorkerPool(nil, 1, nil)
						job := &repository.Job{ID: uuid.New(), UserID: db.user, Type: "source_health", Payload: payload}
						db.jobClaim = repository.JobClaim{ID: job.ID, WorkerID: wp.workerID, Attempts: 1}
						err = jobs.executeSourceHealth(t.Context(), &jobExecution{pool: wp, job: job, claim: db.jobClaim})
					}
					if calls != 1 {
						t.Fatalf("fetch calls=%d", calls)
					}
					wantFailures, wantSuccesses := 0, 0
					if tc.kind != "" {
						wantFailures = 1
					}
					if tc.status == 200 && path != "toc" {
						wantSuccesses = 1
					}
					if record.failureCalls != wantFailures || record.successCalls != wantSuccesses || record.lastKind != tc.kind {
						t.Errorf("health=%+v want failures=%d successes=%d kind=%q", record, wantFailures, wantSuccesses, tc.kind)
					}
					switch {
					case path == "probe":
						if err != nil || db.jobResult["ok"] != (tc.status == 200) {
							t.Errorf("probe result=%#v error=%v", db.jobResult, err)
						}
					case tc.status >= 400:
						var status *fetcher.HTTPStatusError
						if !errors.Is(err, fetcher.ErrUpstreamError) || !errors.As(err, &status) || status.StatusCode != tc.status {
							t.Errorf("wanted typed status %d and upstream sentinel, got %v", tc.status, err)
						}
					case tc.cause != nil:
						if !errors.Is(err, tc.cause) {
							t.Errorf("error=%v want=%v", err, tc.cause)
						}
					case path == "toc":
						if !errors.Is(err, stop) || db.begins != 1 {
							t.Errorf("TOC did not reach persistence boundary: err=%v begin=%d", err, db.begins)
						}
					case err != nil:
						t.Error(err)
					}
				})
			}
		})
	}
}
