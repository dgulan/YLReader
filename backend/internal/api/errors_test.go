package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/parser"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/service"
)

func TestMapErrorToCode(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"nil", nil, http.StatusOK, ""},
		{"deadline", context.DeadlineExceeded, http.StatusServiceUnavailable, "service_unavailable"},
		{"deadline-wrapped", fmt.Errorf("acquire: %w", context.DeadlineExceeded), http.StatusServiceUnavailable, "service_unavailable"},
		// 超时必须优先于 upstream 包装：连接超时被 fetcher 包成 upstream 后仍应是 504。
		{"deadline-before-upstream", fmt.Errorf("%w: %w", fetcher.ErrUpstreamError, context.DeadlineExceeded), http.StatusGatewayTimeout, "source_timeout"},
		{"ssrf", fmt.Errorf("dial: %w", fetcher.ErrSSRFBlocked), http.StatusForbidden, "blocked_private_address"},
		{"unsafe-url", fetcher.ErrUnsafeURL, http.StatusForbidden, "unsafe_url"},
		{"body-too-large", fetcher.ErrBodyTooLarge, http.StatusBadGateway, "response_too_large"},
		{"redirect-limit", fetcher.ErrRedirectTooMany, http.StatusBadGateway, "redirect_limit"},
		{"upstream", fmt.Errorf("%w: boom", fetcher.ErrUpstreamError), http.StatusBadGateway, "source_request_failed"},
		{"sandbox-queue", fmt.Errorf("waiting: %w", sandbox.ErrSandboxQueueTimeout), http.StatusServiceUnavailable, "service_unavailable"},
		{"sandbox-timeout", sandbox.ErrSandboxTimeout, http.StatusGatewayTimeout, "sandbox_timeout"},
		{"sandbox-output", sandbox.ErrSandboxOutputLimit, http.StatusUnprocessableEntity, "sandbox_output_limit"},
		{"sandbox-panic", sandbox.ErrSandboxPanic, http.StatusInternalServerError, "sandbox_panic"},
		{"unsupported-rule", sandbox.ErrUnsupportedRule, http.StatusUnprocessableEntity, "unsupported_rule"},
		{"rule-execution", sandbox.ErrRuleExecution, http.StatusUnprocessableEntity, "rule_execution_failed"},
		{"rule-syntax", parser.ErrRuleSyntax, http.StatusUnprocessableEntity, "rule_execution_failed"},
		{"not-found", repository.ErrNotFound, http.StatusNotFound, "not_found"},
		{"duplicate", repository.ErrDuplicate, http.StatusConflict, "conflict"},
		{"version-conflict", repository.ErrVersionConflict, http.StatusConflict, "conflict"},
		{"chapter-identity-mismatch", service.ErrChapterIdentityMismatch, http.StatusConflict, "chapter_identity_mismatch"},
		{"invalid-argument", repository.ErrInvalidArgument, http.StatusBadRequest, "validation_error"},
		// v1.3：通用 422 语义码（DEF-OAS-04/07 闭环）。
		{"unprocessable", fmt.Errorf("%w: local book", service.ErrUnprocessable), http.StatusUnprocessableEntity, "unprocessable_entity"},
		{"internal", errors.New("boom"), http.StatusInternalServerError, "internal_error"},
	}
	for _, c := range cases {
		status, code := mapErrorToCode(c.err)
		if status != c.status || code != c.code {
			t.Fatalf("%s: mapErrorToCode = (%d,%q), want (%d,%q)", c.name, status, code, c.status, c.code)
		}
	}
}

func TestMessageForCodeIsSafe(t *testing.T) {
	codes := []string{
		"validation_error", "unprocessable_entity", "unauthorized", "forbidden", "not_found", "conflict",
		"chapter_identity_mismatch",
		"source_request_failed", "source_timeout", "blocked_private_address",
		"sandbox_timeout", "rule_execution_failed", "internal_error",
	}
	for _, code := range codes {
		msg := messageForCode(code)
		if msg == "" {
			t.Fatalf("messageForCode(%q) is empty", code)
		}
		if msg == code {
			t.Fatalf("messageForCode(%q) leaks raw code as message", code)
		}
	}
}

func TestWriteErrorClientCanceledVsInternalCanceled(t *testing.T) {
	t.Run("client canceled request records request_canceled for raw and url.Error", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"raw", context.Canceled},
			{"url-error", &url.Error{Op: "Get", URL: "https://example.invalid/ch1", Err: context.Canceled}},
			{"wrapped", fmt.Errorf("fetch: %w", context.Canceled)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				cause := &errorCauseHolder{}
				ctx = context.WithValue(ctx, ctxErrorCause, cause)
				cancel()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/books/test/content", nil).WithContext(ctx)
				rec := httptest.NewRecorder()
				writeError(rec, req, tc.err)
				if rec.Code != http.StatusInternalServerError {
					t.Fatalf("status = %d, want 500", rec.Code)
				}
				if cause.cause != "request_canceled" {
					t.Fatalf("error_cause = %q, want request_canceled", cause.cause)
				}
			})
		}
	})

	t.Run("commit unknown error after cancel preserves wrapErrors cause", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cause := &errorCauseHolder{}
		ctx = context.WithValue(ctx, ctxErrorCause, cause)
		cancel()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/books/import", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		writeError(rec, req, fmt.Errorf("%w: %w", service.ErrCommitFailed, context.Canceled))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if cause.cause == "request_canceled" {
			t.Fatalf("commit unknown error must not be masked as request_canceled")
		}
	})

	t.Run("internal canceled sub-context on live request preserves non-request cause", func(t *testing.T) {
		cause := &errorCauseHolder{}
		ctx := context.WithValue(context.Background(), ctxErrorCause, cause)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/books/import", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		writeError(rec, req, context.Canceled)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if cause.cause != "*errors.errorString" {
			t.Fatalf("error_cause = %q, want *errors.errorString", cause.cause)
		}
	})

	t.Run("client canceled request with unrelated error preserves mapped status", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cause := &errorCauseHolder{}
		ctx = context.WithValue(ctx, ctxErrorCause, cause)
		cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/books/missing", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		writeError(rec, req, repository.ErrNotFound)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}
