package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

type wave28Recorder struct {
	*httptest.ResponseRecorder
	codes []int
}

func (w *wave28Recorder) WriteHeader(status int) {
	w.codes = append(w.codes, status)
	if status < 100 || status >= 200 || status == http.StatusSwitchingProtocols {
		w.ResponseRecorder.WriteHeader(status)
	}
}

type wave28NoFlush struct{ inner *wave28Recorder }

func (w wave28NoFlush) Header() http.Header         { return w.inner.Header() }
func (w wave28NoFlush) WriteHeader(n int)           { w.inner.WriteHeader(n) }
func (w wave28NoFlush) Write(b []byte) (int, error) { return w.inner.Write(b) }

func wave28HTTP(t *testing.T, ctx context.Context, h http.HandlerFunc, noFlush bool, alreadyLogged ...bool) (*wave28Recorder, []map[string]any) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router := NewServer(Deps{Log: logger}).Handler().(chi.Router)
	router.Post("/wave28/{case}", func(w http.ResponseWriter, r *http.Request) {
		if len(alreadyLogged) > 0 && alreadyLogged[0] {
			logger.Error("service commit probe completed")
		}
		h(w, r)
	})
	r := httptest.NewRequest(http.MethodPost, "/wave28/synthetic-path?probe=synthetic-query", strings.NewReader("synthetic-body"))
	r = r.WithContext(ctx)
	r.Header.Set("X-Request-Id", "wave28-request")
	r.Header.Set("X-Fixture-Header", "synthetic-header")
	r.Header.Set("Cookie", "sample=synthetic-cookie")
	w := &wave28Recorder{ResponseRecorder: httptest.NewRecorder()}
	var writer http.ResponseWriter = w
	if noFlush {
		writer = wave28NoFlush{inner: w}
	}
	router.ServeHTTP(writer, r)
	if got := w.Result().Header.Get("X-Request-Id"); got != "wave28-request" {
		t.Errorf("response request ID=%q", got)
	}
	for _, mark := range []string{"synthetic-path", "synthetic-query", "synthetic-body", "synthetic-header", "synthetic-cookie", "synthetic-error-detail", "synthetic-store-path", "synthetic-panic-value", "/work/", "/usr/local/"} {
		if strings.Contains(logs.String(), mark) || strings.Contains(w.Body.String(), mark) {
			t.Errorf("unapproved marker %q reached a log or response", mark)
		}
	}
	var entries []map[string]any
	scanner := bufio.NewScanner(&logs)
	for scanner.Scan() {
		var entry map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			t.Fatal("invalid structured log")
		}
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return w, entries
}

func wave28ErrorResponse(t *testing.T, w *wave28Recorder, status int, code string) {
	t.Helper()
	var body ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("status=%d response lacks valid ErrorResponse", w.Code)
	}
	if w.Code != status || string(body.Error.Code) != code || body.Error.RequestId == nil || *body.Error.RequestId != "wave28-request" || body.Error.Message != messageForCode(code) {
		t.Errorf("unexpected public envelope: status=%d code=%q message=%q has_id=%v", w.Code, body.Error.Code, body.Error.Message, body.Error.RequestId != nil)
	}
}

func wave28Access(t *testing.T, es []map[string]any, status int) map[string]any {
	t.Helper()
	var hits []map[string]any
	for _, v := range es {
		if v["msg"] == "http request" {
			hits = append(hits, v)
		}
	}
	if len(hits) != 1 {
		t.Errorf("access logs=%d want 1", len(hits))
		return nil
	}
	v := hits[0]
	if v["status"] != float64(status) || v["path"] != "/wave28/{case}" || v["request_id"] != "wave28-request" || v["level"] != "INFO" {
		t.Errorf("unexpected safe access metadata: %v", v)
	}
	return v
}

func TestWave28CF0016Diagnostics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		cause  string
		code   string
		status int
	}{
		{"postgres", fmt.Errorf("store: %w", &pgconn.PgError{Code: "42P01", Message: "synthetic-error-detail", Detail: "synthetic-error-detail"}), "postgres_error", "internal_error", 500},
		{"storage", fmt.Errorf("read: %w", &fs.PathError{Op: "read", Path: "synthetic-store-path", Err: errors.New("synthetic-error-detail")}), "filesystem_error", "internal_error", 500},
		{"generic", errors.New("synthetic-error-detail"), "*errors.errorString", "internal_error", 500},
		{"already_logged_commit", fmt.Errorf("%w: %w", service.ErrCommitFailed, &pgconn.PgError{Code: "42P01", Message: "synthetic-error-detail"}), "postgres_error", "internal_error", 500},
		{"validation", fmt.Errorf("%w: synthetic-error-detail", repository.ErrInvalidArgument), "", "validation_error", 400},
		{"conflict", repository.ErrVersionConflict, "", "conflict", 409},
		{"sandbox", sandbox.ErrSandboxPanic, "", "sandbox_panic", 500},
		{"success", nil, "", "", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, entries := wave28HTTP(t, t.Context(), func(w http.ResponseWriter, r *http.Request) {

				if tc.err != nil {
					writeError(w, r, tc.err)
					return
				}
				writeJSON(w, 200, map[string]string{"status": "ok"})
			}, false, tc.name == "already_logged_commit")
			if tc.err != nil {
				wave28ErrorResponse(t, w, tc.status, tc.code)
			}
			access := wave28Access(t, entries, tc.status)
			got, _ := access["error_cause"].(string)
			t.Logf("status=%d code=%q access_count=%d cause=%q", w.Code, tc.code, len(entries), got)
			expectLogs := 1
			if tc.name == "already_logged_commit" {
				expectLogs = 2
			}
			if len(entries) != expectLogs || got != tc.cause {
				t.Errorf("access cause=%q entries=%d want %q/%d", got, len(entries), tc.cause, expectLogs)
			}
		})
	}
}

func wave28Panic() { panic(errors.New("synthetic-panic-value")) }

func TestWave28CF0033Panic(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		send    func(http.ResponseWriter)
		headers string
		body    string
		noFlush bool
	}{
		{"before_header", 500, nil, "[500]", "", false},
		{"after_header", 202, func(w http.ResponseWriter) { w.WriteHeader(202) }, "[202]", "", false},
		{"after_body", 201, func(w http.ResponseWriter) { w.WriteHeader(201); _, _ = w.Write([]byte("partial")) }, "[201]", "partial", false},
		{"after_flush", 200, func(w http.ResponseWriter) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				panic("flush failed")
			}
		}, "[]", "", false},
		{"after_early_hints", 500, func(w http.ResponseWriter) { w.WriteHeader(103) }, "[103 500]", "", false},
		{"unsupported_flush", 500, func(w http.ResponseWriter) {
			if err := http.NewResponseController(w).Flush(); !errors.Is(err, http.ErrNotSupported) {
				panic("invalid unsupported flush contract")
			}
		}, "[500]", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, es := wave28HTTP(t, t.Context(), func(w http.ResponseWriter, r *http.Request) {
				if tc.send != nil {
					tc.send(w)
				}
				wave28Panic()
			}, tc.noFlush)
			if tc.status == 500 {
				wave28ErrorResponse(t, w, 500, "internal_error")
			} else if w.Body.String() != tc.body {
				t.Errorf("committed response received extra body bytes: size=%d want=%d", w.Body.Len(), len(tc.body))
			}
			if w.Code != tc.status || fmt.Sprint(w.codes) != tc.headers {
				t.Errorf("observed status=%d writes=%v want=%d %s", w.Code, w.codes, tc.status, tc.headers)
			}
			wave28Access(t, es, tc.status)
			var panicLogs []map[string]any
			for _, v := range es {
				if v["msg"] == "panic recovered" {
					panicLogs = append(panicLogs, v)
				}
			}
			t.Logf("status=%d header_calls=%v total_logs=%d recover_logs=%d", w.Code, w.codes, len(es), len(panicLogs))
			if len(es) != 2 || len(panicLogs) != 1 {
				t.Errorf("got %d total/%d recovery logs, want 2/1", len(es), len(panicLogs))
			}
			if len(panicLogs) != 1 {
				return
			}
			p := panicLogs[0]
			if p["level"] != "ERROR" || p["request_id"] != "wave28-request" || p["path"] != "/wave28/{case}" || p["panic_type"] != "*errors.errorString" {
				t.Errorf("recovery correlation or type missing")
			}
			stack, ok := p["stack"].([]any)
			if !ok || len(stack) == 0 || len(stack) > 8 {
				t.Errorf("invalid bounded stack")
				return
			}
			found := false
			for _, v := range stack {
				f, ok := v.(map[string]any)
				if !ok {
					t.Errorf("unexpected stack shape")
					continue
				}
				function, _ := f["function"].(string)
				line, _ := f["line"].(float64)
				found = found || strings.HasSuffix(function, ".wave28Panic")
				if len(f) != 2 || !strings.HasPrefix(function, "yreader/backend/") || line <= 0 {
					t.Errorf("invalid stack projection")
				}
			}
			if !found {
				t.Errorf("missing fixture function in application stack")
			}
		})
	}
}

func TestWave28ResponseControls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		writes string
		body   string
		run    http.HandlerFunc
	}{
		{"implicit", 200, "[]", "ok", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }},
	} {
		if tc.run == nil {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			w, es := wave28HTTP(t, t.Context(), tc.run, false)
			if fmt.Sprint(w.codes) != tc.writes || w.Body.String() != tc.body {
				t.Errorf("unexpected response")
			}
			wave28Access(t, es, tc.status)
		})
	}
	t.Run("stream", func(t *testing.T) {
		w, es := wave28HTTP(t, t.Context(), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte("{\"type\":\"group\"}\n"))
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			_, _ = w.Write([]byte("{\"type\":\"done\"}\n"))
		}, false)
		if !w.Flushed || w.Body.String() != "{\"type\":\"group\"}\n{\"type\":\"done\"}\n" || w.Header().Get("Content-Type") != "application/x-ndjson" {
			t.Error("stream changed")
		}
		wave28Access(t, es, 200)
	})
	t.Run("duplicate_final_header", func(t *testing.T) {
		w, es := wave28HTTP(t, t.Context(), func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(202)
			w.WriteHeader(409)
		}, false)
		if fmt.Sprint(w.codes) != "[202]" || w.Code != 202 {
			t.Errorf("status=%d writes=%v", w.Code, w.codes)
		}
		wave28Access(t, es, 202)
	})
}

func TestWave28CF0017ContractReadback(t *testing.T) {
	for _, name := range []string{"upstream", "db", "request_canceled", "suboperation_canceled", "ordinary"} {
		t.Run(name, func(t *testing.T) {
			ctx, err := wave28Cause(t.Context(), name)
			w, es := wave28HTTP(t, ctx, func(w http.ResponseWriter, r *http.Request) { writeError(w, r, err) }, false)
			status, code := 500, "internal_error"
			if name == "upstream" {
				status, code = 504, "source_timeout"
			} else if name == "db" {
				status, code = 503, "service_unavailable"
			}
			wave28ErrorResponse(t, w, status, code)
			access := wave28Access(t, es, status)
			t.Logf("cause_case=%s ctx=%v status=%d code=%s diagnostic=%v", name, ctx.Err(), w.Code, code, access["error_cause"])
		})
	}
}
func wave28Cause(ctx context.Context, name string) (context.Context, error) {
	switch name {
	case "upstream":
		return ctx, fmt.Errorf("%w: %w", fetcher.ErrUpstreamError, &url.Error{Op: "Get", URL: "https://fixture.invalid/", Err: context.DeadlineExceeded})
	case "db":
		return ctx, fmt.Errorf("database acquisition: %w", context.DeadlineExceeded)
	case "request_canceled":
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, fmt.Errorf("request operation: %w", ctx.Err())
	case "suboperation_canceled":
		child, cancel := context.WithCancel(ctx)
		cancel()
		return ctx, fmt.Errorf("internal operation: %w", child.Err())
	default:
		return ctx, errors.New("synthetic-error-detail")
	}
}
