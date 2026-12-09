package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// IdempotencyKeyValidation enforces the optional header on contracted operations.
// It does not provide response deduplication.
func IdempotencyKeyValidation(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
			contracted := r.Method == http.MethodPost && (r.URL.Path == "/api/v1/sources" || r.URL.Path == "/api/v1/sources/import" || r.URL.Path == "/api/v1/sources/import-url" || r.URL.Path == "/api/v1/books")
			if len(parts) == 3 && parts[0] == "books" {
				contracted = (r.Method == http.MethodPut && parts[2] == "progress") || (r.Method == http.MethodPost && parts[2] == "cache")
			}
			if values, present := r.Header["Idempotency-Key"]; contracted && present {
				if len(values) != 1 || !utf8.ValidString(values[0]) || utf8.RuneCountInString(values[0]) < 8 || utf8.RuneCountInString(values[0]) > 128 {
					writeErrorCode(w, r, http.StatusBadRequest, "validation_error")
					return
				}
				log.Info("idempotency key received", "idempotency_key", values[0], "request_id", requestIDFrom(r.Context()))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ctxKey 是本包私有的 context key 类型，避免与其它包冲突。
type ctxKey int

const (
	ctxRequestID ctxKey = iota
	ctxUserID
	ctxTokenVersion
	ctxAuditUser
	ctxErrorCause
)

type auditUser struct{ id uuid.UUID }

type errorCauseHolder struct{ cause string }

func recordErrorCause(ctx context.Context, cause string) {
	if cause == "" || ctx == nil {
		return
	}
	if h, ok := ctx.Value(ctxErrorCause).(*errorCauseHolder); ok && h != nil {
		h.cause = cause
	}
}

func logRoute(r *http.Request) string {
	if route := chi.RouteContext(r.Context()); route != nil && route.RoutePattern() != "" {
		return route.RoutePattern()
	}
	return "unmatched"
}

// requestIDFrom 从 context 取请求 ID（不存在返回空串）。
func requestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(ctxRequestID).(string); ok {
		return v
	}
	return ""
}

// userIDFrom 从 context 取已认证用户 ID（未认证返回 uuid.Nil）。
func userIDFrom(ctx context.Context) uuid.UUID {
	if v, ok := ctx.Value(ctxUserID).(uuid.UUID); ok {
		return v
	}
	return uuid.Nil
}

// RequestID 生成或透传 X-Request-Id，并写入响应头与 context。
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = "req_" + uuid.NewString()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxRequestID, id)))
	})
}

type panicFrame struct {
	Function string `json:"function"`
	Line     int    `json:"line"`
}

const (
	maxPanicStackFrames = 8
	appModulePrefix     = "yreader/backend/"
)

// safeAppStack 仅采集受限数量的本模块函数名与行号，不输出本地文件路径或外部运行时细节。
func safeAppStack() []panicFrame {
	var pcs [64]uintptr
	n := runtime.Callers(2, pcs[:])
	if n == 0 {
		return nil
	}
	frames := runtime.CallersFrames(pcs[:n])
	out := make([]panicFrame, 0, maxPanicStackFrames)
	for {
		frame, more := frames.Next()
		if strings.HasPrefix(frame.Function, appModulePrefix) &&
			!strings.HasPrefix(frame.Function, "yreader/backend/internal/api.Recover.") &&
			frame.Function != "yreader/backend/internal/api.safeAppStack" &&
			frame.Line > 0 {
			out = append(out, panicFrame{
				Function: frame.Function,
				Line:     frame.Line,
			})
			if len(out) == maxPanicStackFrames {
				break
			}
		}
		if !more {
			break
		}
	}
	return out
}

// Recover 捕获 handler panic，在尚未提交最终响应时返回 500 internal_error，并输出关联脱敏诊断日志。
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					if !responseCommitted(w) {
						writeErrorCode(w, r, http.StatusInternalServerError, "internal_error")
					}
					log.Error("panic recovered",
						"path", logRoute(r),
						"request_id", requestIDFrom(r.Context()),
						"panic_type", fmt.Sprintf("%T", rec),
						"stack", safeAppStack(),
					)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// statusWriter 记录响应状态码及最终响应提交状态供日志与恢复中间件使用。
type statusWriter struct {
	http.ResponseWriter
	status    int
	committed bool
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func isInformationalStatus(code int) bool {
	return code >= 100 && code < 200 && code != http.StatusSwitchingProtocols
}

func (w *statusWriter) WriteHeader(code int) {
	if w.committed {
		return
	}
	if isInformationalStatus(code) {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.ResponseWriter.WriteHeader(code)
	w.status = code
	w.committed = true
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.committed {
		w.status = http.StatusOK
		w.committed = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if errors.Is(err, http.ErrNotSupported) {
		return err
	}
	if !w.committed {
		w.status = http.StatusOK
		w.committed = true
	}
	return err
}

func responseCommitted(w http.ResponseWriter) bool {
	for w != nil {
		if sw, ok := w.(*statusWriter); ok {
			return sw.committed
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return false
		}
		w = u.Unwrap()
	}
	return false
}

// Logging 输出结构化访问日志（X-Request-Id 已由 RequestID 注入）。
func Logging(log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			user := &auditUser{}
			cause := &errorCauseHolder{}
			ctx := context.WithValue(r.Context(), ctxAuditUser, user)
			ctx = context.WithValue(ctx, ctxErrorCause, cause)
			r = r.WithContext(ctx)
			sw := &statusWriter{ResponseWriter: w}
			defer func() {
				status := sw.status
				if status == 0 {
					status = http.StatusOK
				}
				args := []any{
					"method", r.Method,
					"path", logRoute(r),
					"user_id", user.id.String(),
					"status", status,
					"duration_ms", time.Since(start).Milliseconds(),
					"request_id", requestIDFrom(r.Context()),
				}
				if cause.cause != "" {
					args = append(args, "error_cause", cause.cause)
				}
				log.Info("http request", args...)
			}()
			next.ServeHTTP(sw, r)
		})
	}
}
