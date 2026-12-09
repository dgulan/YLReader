package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type wave28R1CommitThenErrFlush struct {
	*wave28Recorder
	err error
}

func (w *wave28R1CommitThenErrFlush) FlushError() error {
	w.ResponseRecorder.Flush()
	return w.err
}

type wave28R1WrappedUnsupportedFlush struct {
	*wave28Recorder
}

func (w *wave28R1WrappedUnsupportedFlush) FlushError() error {
	return fmt.Errorf("stream flush: %w", http.ErrNotSupported)
}

func wave28R1HTTP(t *testing.T, wrap func(*wave28Recorder) http.ResponseWriter, h http.HandlerFunc) (*wave28Recorder, []map[string]any) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	router := NewServer(Deps{Log: logger}).Handler().(chi.Router)
	router.Post("/wave28/{case}", h)
	r := httptest.NewRequest(http.MethodPost, "/wave28/synthetic-path?probe=synthetic-query", strings.NewReader("synthetic-body"))
	r = r.WithContext(context.Background())
	r.Header.Set("X-Request-Id", "wave28-request")
	r.Header.Set("X-Fixture-Header", "synthetic-header")
	r.Header.Set("Cookie", "sample=synthetic-cookie")
	rec := &wave28Recorder{ResponseRecorder: httptest.NewRecorder()}
	var writer http.ResponseWriter = rec
	if wrap != nil {
		writer = wrap(rec)
	}
	router.ServeHTTP(writer, r)
	if got := rec.Result().Header.Get("X-Request-Id"); got != "wave28-request" {
		t.Errorf("response request ID=%q", got)
	}
	for _, mark := range []string{"synthetic-path", "synthetic-query", "synthetic-body", "synthetic-header", "synthetic-cookie", "synthetic-flush-error", "synthetic-panic-value", "invalid WriteHeader code", "/work/", "/usr/local/"} {
		if strings.Contains(logs.String(), mark) || strings.Contains(rec.Body.String(), mark) {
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
	return rec, entries
}

func wave28R1AssertRecoverLog(t *testing.T, es []map[string]any, wantType string, wantFuncSuffix string) {
	t.Helper()
	var panicLogs []map[string]any
	for _, v := range es {
		if v["msg"] == "panic recovered" {
			panicLogs = append(panicLogs, v)
		}
	}
	if len(es) != 2 || len(panicLogs) != 1 {
		t.Errorf("got %d total/%d recovery logs, want 2/1", len(es), len(panicLogs))
		return
	}
	p := panicLogs[0]
	if p["level"] != "ERROR" || p["request_id"] != "wave28-request" || p["path"] != "/wave28/{case}" || p["panic_type"] != wantType {
		t.Errorf("unexpected recovery metadata: level=%v request_id=%v path=%v panic_type=%v want=%q", p["level"], p["request_id"], p["path"], p["panic_type"], wantType)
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
		found = found || strings.HasSuffix(function, wantFuncSuffix)
		if len(f) != 2 || !strings.HasPrefix(function, "yreader/backend/") || line <= 0 {
			t.Errorf("invalid stack projection")
		}
	}
	if !found {
		t.Errorf("missing expected function suffix %q in application stack", wantFuncSuffix)
	}
}

func TestWave28R1AUD01InvalidStatusCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
	}{
		{"write_header_zero", 0},
		{"write_header_out_of_range", 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, es := wave28R1HTTP(t, nil, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.code)
			})
			wave28ErrorResponse(t, w, http.StatusInternalServerError, "internal_error")
			wantWrites := fmt.Sprintf("[%d 500]", tc.code)
			if w.Code != http.StatusInternalServerError || fmt.Sprint(w.codes) != wantWrites {
				t.Errorf("observed status=%d writes=%v want=500 %s", w.Code, w.codes, wantWrites)
			}
			wave28Access(t, es, http.StatusInternalServerError)
			wave28R1AssertRecoverLog(t, es, "string", ".(*statusWriter).WriteHeader")
			t.Logf("invalid_code=%d status=%d writes=%v total_logs=%d", tc.code, w.Code, w.codes, len(es))
		})
	}
	t.Run("valid_final_then_invalid_ignored", func(t *testing.T) {
		w, es := wave28R1HTTP(t, nil, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusAccepted)
			w.WriteHeader(0)
		})
		if w.Code != http.StatusAccepted || fmt.Sprint(w.codes) != "[202]" || w.Body.Len() != 0 {
			t.Errorf("status=%d writes=%v body_len=%d", w.Code, w.codes, w.Body.Len())
		}
		if len(es) != 1 {
			t.Errorf("total_logs=%d want 1", len(es))
		}
		wave28Access(t, es, http.StatusAccepted)
	})
}

func TestWave28R1AUD02FlushCommitThenError(t *testing.T) {
	errFlush := errors.New("synthetic-flush-error")

	t.Run("commit_then_error_before_panic", func(t *testing.T) {
		var observedErr error
		w, es := wave28R1HTTP(t, func(rec *wave28Recorder) http.ResponseWriter {
			return &wave28R1CommitThenErrFlush{wave28Recorder: rec, err: errFlush}
		}, func(w http.ResponseWriter, r *http.Request) {
			observedErr = http.NewResponseController(w).Flush()
			wave28Panic()
		})
		if !errors.Is(observedErr, errFlush) {
			t.Errorf("flush error chain lost: got %v", observedErr)
		}
		if !w.Flushed || w.Code != http.StatusOK || fmt.Sprint(w.codes) != "[]" || w.Body.Len() != 0 {
			t.Errorf("committed flush-error response corrupted: flushed=%v status=%d writes=%v body_len=%d", w.Flushed, w.Code, w.codes, w.Body.Len())
		}
		wave28Access(t, es, http.StatusOK)
		wave28R1AssertRecoverLog(t, es, "*errors.errorString", ".wave28Panic")
		t.Logf("flushed=%v status=%d writes=%v body_len=%d total_logs=%d", w.Flushed, w.Code, w.codes, w.Body.Len(), len(es))
	})

	t.Run("commit_then_error_after_header_and_body", func(t *testing.T) {
		var observedErr error
		w, es := wave28R1HTTP(t, func(rec *wave28Recorder) http.ResponseWriter {
			return &wave28R1CommitThenErrFlush{wave28Recorder: rec, err: errFlush}
		}, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("partial"))
			observedErr = http.NewResponseController(w).Flush()
			wave28Panic()
		})
		if !errors.Is(observedErr, errFlush) {
			t.Errorf("flush error chain lost: got %v", observedErr)
		}
		if !w.Flushed || w.Code != http.StatusCreated || fmt.Sprint(w.codes) != "[201]" || w.Body.String() != "partial" {
			t.Errorf("committed response corrupted: flushed=%v status=%d writes=%v body=%q", w.Flushed, w.Code, w.codes, w.Body.String())
		}
		wave28Access(t, es, http.StatusCreated)
		wave28R1AssertRecoverLog(t, es, "*errors.errorString", ".wave28Panic")
	})

	t.Run("wrapped_err_not_supported_stays_uncommitted", func(t *testing.T) {
		var observedErr error
		w, es := wave28R1HTTP(t, func(rec *wave28Recorder) http.ResponseWriter {
			return &wave28R1WrappedUnsupportedFlush{wave28Recorder: rec}
		}, func(w http.ResponseWriter, r *http.Request) {
			observedErr = http.NewResponseController(w).Flush()
			wave28Panic()
		})
		if !errors.Is(observedErr, http.ErrNotSupported) {
			t.Errorf("expected ErrNotSupported, got %v", observedErr)
		}
		wave28ErrorResponse(t, w, http.StatusInternalServerError, "internal_error")
		if w.Code != http.StatusInternalServerError || fmt.Sprint(w.codes) != "[500]" {
			t.Errorf("status=%d writes=%v want=500 [500]", w.Code, w.codes)
		}
		wave28Access(t, es, http.StatusInternalServerError)
		wave28R1AssertRecoverLog(t, es, "*errors.errorString", ".wave28Panic")
	})
}
