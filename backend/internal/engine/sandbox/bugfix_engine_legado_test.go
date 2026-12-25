//go:build linux

package sandbox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
	"yreader/backend/internal/engine/fetcher"
)

func TestBatch4YLB014ContextVars(t *testing.T) {
	s := New(Config{}, nil)
	vars := map[string]any{"key": "word", "page": 2, "baseUrl": "https://example.com", "__yl_reader_rule_data": "synthetic-internal"}
	for _, c := range []struct{ code, want string }{
		{`java.get("key")+":"+java.get("page")+":"+java.get("baseUrl")`, "word:2:https://example.com"},
		{`java.put("key","override");java.get("key")`, "override"},
		{`java.get("__yl_reader_rule_data")`, ""},
	} {
		got, e := s.Eval(t.Context(), c.code, vars)
		if e != nil || got != c.want {
			t.Errorf("%s got %q %v", c.code, got, e)
		}
	}
}
func TestBatch4YLB015CaughtHTTP(t *testing.T) {
	s := New(Config{}, workerHTTPFunc(func(context.Context, string, string, []byte) ([]byte, error) {
		return nil, errors.New("synthetic mirror failure")
	}))
	got, e := s.Eval(t.Context(), `try { java.ajax("https://mirror1.example/a"); } catch (e) { "fallback"; }`, nil)
	if e != nil || got != "fallback" {
		t.Fatal(got, e)
	}
	if _, e = s.Eval(t.Context(), `java.ajax("https://mirror1.example/a")`, nil); !errors.Is(e, ErrRuleExecution) {
		t.Fatal(e)
	}
}
func TestBatch4SafetyCaughtErrorDoesNotMaskOutputCap(t *testing.T) {
	s := New(Config{OutputLimit: 16}, workerHTTPFunc(func(_ context.Context, _, u string, _ []byte) ([]byte, error) {
		if u == "https://synthetic.invalid/fail" {
			return nil, errors.New("synthetic failure")
		}
		return []byte("recovered"), nil
	}))
	got, e := s.Eval(t.Context(), `try{java.ajax("https://synthetic.invalid/fail")}catch(e){};java.ajax("https://synthetic.invalid/ok")`, nil)
	if e != nil || got != "recovered" {
		t.Fatal(got, e)
	}
	_, e = s.Eval(t.Context(), `try{java.ajax("https://synthetic.invalid/fail")}catch(e){};"x".repeat(100)`, nil)
	if !errors.Is(e, ErrSandboxOutputLimit) {
		t.Fatal(e)
	}
}

func TestBatch4SafetyCaughtSSRF(t *testing.T) {
	var hit, blocked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Add(1) }))
	defer target.Close()
	f := fetcher.New(fetcher.Config{OnBlockedRequest: func(string) { blocked.Add(1) }})
	client := workerHTTPFunc(func(ctx context.Context, m, u string, b []byte) ([]byte, error) {
		r, e := f.Fetch(ctx, m, u, nil, nil)
		if e != nil {
			return nil, e
		}
		return r.Body, nil
	})
	s := New(Config{}, client)
	got, e := s.Eval(t.Context(), `try {java.ajax("`+target.URL+`");} catch(e){"ok";}`, nil)
	if e != nil || got != "ok" || hit.Load() != 0 || blocked.Load() != 1 {
		t.Fatal(got, e, hit.Load(), blocked.Load())
	}
}
func TestBatch4SafetyTimeout(t *testing.T) {
	s := New(Config{}, workerHTTPFunc(func(ctx context.Context, _, _ string, _ []byte) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }))
	if s.cfg.ScriptTimeout != 3*time.Second {
		t.Fatal("script budget changed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Millisecond)
	defer cancel()
	_, e := s.Eval(ctx, `try{java.ajax("https://synthetic.invalid/slow")}catch(e){"ok"}`, nil)
	if !errors.Is(e, ErrSandboxTimeout) || ctx.Err() == nil {
		t.Fatal(e, ctx.Err())
	}
}
func TestBatch4RealWorker(t *testing.T) {
	path := os.Getenv("TEST_BATCH4_WORKER_SOCKET")
	if path == "" {
		t.Skip("requires isolated worker container")
	}
	var calls atomic.Int32
	s, e := NewRemote(Config{}, workerHTTPFunc(func(_ context.Context, _, u string, _ []byte) ([]byte, error) {
		calls.Add(1)
		if u == "https://synthetic.invalid/fail" {
			return nil, errors.New("synthetic upstream failure")
		}
		return []byte("ok"), nil
	}), []string{path})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Probe(t.Context()); e != nil {
		t.Fatal(e)
	}
	got, e := s.Eval(t.Context(), `java.get("key")+":"+java.get("page")+":"+java.get("__yl_reader_rule_data")`, map[string]any{"key": "book", "page": 2, "__yl_reader_rule_data": "internal"})
	if e != nil || got != "book:2:" {
		t.Fatal(got, e)
	}
	got, e = s.Eval(t.Context(), `try{java.ajax("https://synthetic.invalid/fail")}catch(e){"fallback"}`, nil)
	if e != nil || got != "fallback" {
		t.Fatal(got, e)
	}
	calls.Store(0)
	got, e = s.Eval(t.Context(), `for(var i=0;i<70;i++){try{java.ajax("https://synthetic.invalid/ok")}catch(e){}};"bounded"`, nil)
	if e != nil || got != "bounded" || calls.Load() != workerHTTPMax {
		t.Fatal(got, e, calls.Load())
	}
}
