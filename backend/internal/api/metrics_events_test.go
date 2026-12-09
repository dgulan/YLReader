package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/sandbox"
)

func TestRuntimeTelemetryExposition(t *testing.T) {
	handler := api.NewServer(api.Deps{}).OpsHandler()
	scrape := func() map[string]float64 {
		t.Helper()
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("metrics status = %d", res.Code)
		}
		values := make(map[string]float64)
		for _, line := range strings.Split(res.Body.String(), "\n") {
			if strings.HasPrefix(line, "yreader_sandbox_executions_total{") || strings.HasPrefix(line, "yreader_ssrf_blocked_total{") {
				name, value, _ := strings.Cut(line, " ")
				number, err := strconv.ParseFloat(value, 64)
				if err != nil {
					t.Fatalf("invalid metric sample %q: %v", line, err)
				}
				values[name] = number
			}
		}
		return values
	}
	before := scrape()
	sb := sandbox.New(sandbox.Config{OnEvaluation: api.RecordSandboxEvaluation}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = sb.EvalValue(ctx, `"never evaluated"`, nil)
	_, _ = sb.Eval(context.Background(), `"ok"`, nil)
	_, _ = sb.Eval(context.Background(), `throw new Error("fixture")`, nil)
	api.RecordSandboxEvaluation(sandbox.ErrSandboxPanic)
	api.RecordBlockedRequest("private")
	api.RecordBlockedRequest("unrecognized fixture")
	want := map[string]float64{
		`yreader_sandbox_executions_total{outcome="ok"}`:      1,
		`yreader_sandbox_executions_total{outcome="timeout"}`: 1,
		`yreader_sandbox_executions_total{outcome="error"}`:   1,
		`yreader_sandbox_executions_total{outcome="panic"}`:   1,
		`yreader_ssrf_blocked_total{reason="private"}`:        1,
		`yreader_ssrf_blocked_total{reason="loopback"}`:       0,
		`yreader_ssrf_blocked_total{reason="mapped"}`:         0,
		`yreader_ssrf_blocked_total{reason="nat64"}`:          0,
		`yreader_ssrf_blocked_total{reason="other"}`:          1,
	}
	after := scrape()
	if len(before) != len(want) || len(after) != len(want) {
		t.Fatalf("expected only existing metric series, got %v before and %v after", before, after)
	}
	for name, expected := range want {
		start, initial := before[name]
		end, final := after[name]
		if !initial || !final || end-start != expected {
			t.Errorf("%s delta=%v, want %v", name, end-start, expected)
		}
	}
}
