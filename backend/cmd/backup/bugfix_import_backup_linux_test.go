package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBatch1LibraryCheckCLI(t *testing.T) {
	root := t.TempDir()
	var out, errs bytes.Buffer
	call := func(args ...string) int {
		out.Reset()
		errs.Reset()
		return run(t.Context(), args, &out, &errs, nil, nil)
	}
	if code := call("v2-library-check", "--storage", root); code != 0 {
		t.Fatalf("empty check exit=%d %s", code, errs.String())
	}
	var v struct {
		OK     bool  `json:"ok"`
		Issues []any `json:"issues"`
	}
	if e := json.Unmarshal(out.Bytes(), &v); e != nil || !v.OK || v.Issues == nil || len(v.Issues) != 0 {
		t.Fatalf("empty output %s", out.String())
	}
	p := filepath.Join(root, "local", "10000000-0000-4000-8000-000000000001", "cover.svg")
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	data := []byte("SYNTHETIC_NEVER_PRINT_CONTENT")
	if e := os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	if code := call("v2-library-check", "--storage", root); code != 4 || bytes.Contains(out.Bytes(), data) || bytes.Contains(out.Bytes(), []byte(root)) {
		t.Fatalf("invalid report exit=%d", code)
	}
	if b, e := os.ReadFile(p); e != nil || !bytes.Equal(b, data) {
		t.Fatal("object changed")
	}
	if code := call("v2-library-check", "--storage", "relative"); code != 2 {
		t.Fatalf("relative exit=%d", code)
	}
	if code := call("v2-library-check", "--storage", root, "--file", "bad"); code != 2 {
		t.Fatalf("extra arg exit=%d", code)
	}
	if code := call("v2-library-check", "--storage", filepath.Join(root, "missing")); code != 3 {
		t.Fatalf("missing exit=%d", code)
	}
}
