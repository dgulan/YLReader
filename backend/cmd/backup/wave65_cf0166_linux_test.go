package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yreader/backend/internal/pkg/storage"
)

const w65c0166Target = "W65-LOCAL-SYNTHETIC-OBSERVATION"
const w65c0166Reader = "W65-SYNTH-GET-ONLY"

// Data maps are prepared before observation. The replacement stream is an
// independently precomputed observation, never a write or state transition.
type w65c0166Records struct {
	first      map[string][]byte
	substitute map[string]w65c0166Edge
}
type w65c0166Edge struct {
	at    int
	bytes []byte
	err   error
}
type w65c0166GetOnly struct {
	src w65c0166Records
	n   map[string]int
}

func (r *w65c0166GetOnly) Get(ctx context.Context, k string) (io.ReadCloser, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	r.n[k]++
	v, exists := r.src.first[k]
	if e, found := r.src.substitute[k]; found && r.n[k] >= e.at {
		if e.err != nil {
			return nil, e.err
		}
		v, exists = e.bytes, true
	}
	if !exists {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(v)), nil
}

// Close is a local lifetime flag for the existing CLI, not a writer.
type w65c0166CLI struct {
	*w65c0166GetOnly
	closed bool
}

func (r *w65c0166CLI) Close() error { r.closed = true; return nil }
func w65c0166Hash(b []byte) string  { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }
func w65c0166Encode(x any) []byte {
	b, e := json.Marshal(x)
	if e != nil {
		panic(e)
	}
	return b
}
func w65c0166Decode(b []byte) map[string]any {
	var m map[string]any
	if e := json.Unmarshal(b, &m); e != nil {
		panic(e)
	}
	return m
}
func w65c0166Edit(d map[string][]byte, k string, f func(map[string]any)) {
	m := w65c0166Decode(d[k])
	f(m)
	d[k] = w65c0166Encode(m)
}
func w65c0166Plain(d map[string][]byte, p string) {
	delete(d, p+"handover-review.json")
	delete(d, p+"handover-registration.json")
}
func w65c0166Log(t *testing.T, x any) { t.Helper(); t.Logf("W65_OBS %s", w65c0166Encode(x)) }
func w65c0166NoAuthority(t *testing.T, m map[string]any) {
	t.Helper()
	for k, v := range m {
		if child, ok := v.(map[string]any); ok {
			w65c0166NoAuthority(t, child)
		}
		if strings.HasSuffix(k, "_authorized") || k == "ready_for_cutover" {
			if v != false {
				t.Fatalf("authorization flag not false: %s", k)
			}
		}
		if k == "session_id" || k == "user_id" || k == "user_ids" {
			t.Fatal("unexpected identifier field")
		}
	}
}
func w65c0166CheckRoot(t *testing.T) string {
	t.Helper()
	root := os.Getenv("W65_CONTROL_ROOT")
	temp := os.TempDir()
	if !filepath.IsAbs(root) || filepath.Dir(root) != filepath.Dir(temp) || root == temp || os.Getenv("GOTMPDIR") != "" {
		t.Fatal("fixture identity mismatch")
	}
	if resolved, e := filepath.EvalSymlinks(root); e != nil || resolved != root {
		t.Fatal("control root mismatch")
	}
	info, err := os.Stat(root)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("control mode mismatch")
	}
	sample := t.TempDir()
	if !strings.HasPrefix(sample, temp+string(os.PathSeparator)) {
		t.Fatal("test temp not bound")
	}
	return root
}
func w65c0166Observe(t *testing.T, which, id string, src w65c0166Records, now time.Time) map[string]any {
	t.Helper()
	root := w65c0166CheckRoot(t)
	original := w65c0166Hash(w65c0166Encode(src.first))
	got := map[string]any{}
	for _, format := range []string{"json", "text"} {
		reader := &w65c0166CLI{w65c0166GetOnly: &w65c0166GetOnly{src: src, n: map[string]int{}}}
		var writes interface {
			CreateOnly(context.Context, string, io.Reader, int64) error
		}
		if _, bad := any(reader).(interface {
			CreateOnly(context.Context, string, io.Reader, int64) error
		}); bad || writes != nil {
			t.Fatal("unexpected writer")
		}
		if _, bad := any(reader).(interface {
			CompareAndSwap(context.Context, string, string, []byte) error
		}); bad {
			t.Fatal("unexpected updater")
		}
		var output, stderr bytes.Buffer
		code := run(context.Background(), []string{which, "--control-root", root, "--operation", id, "--format", format}, &output, &stderr, func(path string) (controlReader, error) {
			if path != root {
				return nil, errors.New("scope mismatch")
			}
			return reader, nil
		}, func() time.Time { return now })
		if !reader.closed || stderr.Len() != 0 || code != 0 && code != 4 {
			t.Fatalf("invalid observation: exit=%d; diagnostic stdout/stderr withheld", code)
		}
		m := map[string]any{"entry": which, "format": format, "exit": code, "reader": w65c0166Reader, "target": w65c0166Target, "get_count": 0}
		total := 0
		for _, n := range reader.n {
			total += n
		}
		m["get_count"] = total
		if format == "json" {
			var r map[string]any
			if json.Unmarshal(output.Bytes(), &r) != nil {
				t.Fatal("diagnostic decode failed")
			}
			w65c0166NoAuthority(t, r)
			delete(r, "operation_id")
			m["output"] = r
			r["_fixture_exit"] = code
			got = r
		} else {
			s := output.String()
			if strings.Contains(s, id) || strings.Contains(s, "session_id") || strings.Contains(s, "user_id") || strings.Contains(s, "synthetic read error") {
				t.Fatal("text leaked synthetic identifier/error")
			}
			if !strings.Contains(s, "否") {
				t.Fatal("text lacks negative authorization")
			}
			m["output"] = s
			got["_fixture_text"] = s
			if code != got["_fixture_exit"] {
				t.Error("JSON/text exit mismatch")
			}
		}
		w65c0166Log(t, m)
	}
	if w65c0166Hash(w65c0166Encode(src.first)) != original {
		t.Fatal("frozen synthetic input mutated")
	}
	return got
}
func w65c0166Eq(t *testing.T, obs map[string]any, key, want string) {
	t.Helper()
	if obs[key] != want {
		t.Errorf("contract %s: got %v, want %s", key, obs[key], want)
	}
}

func w65c0166Want(t *testing.T, m map[string]any, exit int, text ...string) {
	t.Helper()
	if m["_fixture_exit"] != exit {
		t.Errorf("diagnostic exit=%v, want %d", m["_fixture_exit"], exit)
	}
	s, _ := m["_fixture_text"].(string)
	for _, want := range text {
		if !strings.Contains(s, want) {
			t.Errorf("text missing %q", want)
		}
	}
}

func TestW65Target0166(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason, fresh string
		exit                        int
	}{
		{"normal_complete", "responses_observed", "response_claims_not_database_proof", "fresh", 0},
		{"partial_fresh", "outcome_unknown", "partial_or_unknown_responses", "fresh", 4},
		{"partial_expired", "outcome_unknown", "partial_or_unknown_responses", "expired", 4},
		{"parent_expired", "outcome_unknown", "response_parent_unconfirmed", "expired", 4},
		{"complete_expired", "stale", "stale_records_outcome_not_inferred", "expired", 4},
		{"generation_and_expired", "stale", "stale_records_outcome_not_inferred", "expired", 4},
		{"binding_invalid", "inconsistent", "chain_binding_mismatch", "not_observed", 4},
		{"missing_intent", "intent_not_observed", "no_intent_observed_no_authority", "not_observed", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, id, clock := behaviorCommandFixture()
			p := "operations/" + id + "/"
			b := p + "behavior-actions/0/"
			w65c0166Plain(r.data, p)
			now := clock()
			switch tc.name {
			case "partial_fresh", "partial_expired", "generation_and_expired":
				delete(r.data, b+"logout.json")
			case "parent_expired":
				delete(r.data, b+"response.json")
			case "binding_invalid":
				w65c0166Edit(r.data, b+"logout.json", func(m map[string]any) { m["parent_sha256"] = strings.Repeat("7", 64) })
			case "missing_intent":
				for k := range r.data {
					if strings.Contains(k, "behavior-") {
						delete(r.data, k)
					}
				}
			}
			if tc.name == "generation_and_expired" {
				w65c0166Edit(r.data, p+"state.json", func(m map[string]any) { m["generation"] = m["generation"].(float64) + 1 })
			}
			if strings.Contains(tc.name, "expired") {
				now = now.Add(2 * time.Minute)
			}
			m := w65c0166Observe(t, "behavior-status", id, w65c0166Records{r.data, nil}, now)
			w65c0166Eq(t, m, "status", tc.status)
			w65c0166Eq(t, m, "reason", tc.reason)
			w65c0166Eq(t, m, "record_freshness", tc.fresh)
			w65c0166Want(t, m, tc.exit, "诊断状态: "+tc.status, "原因: "+tc.reason, "账本记录时效: "+tc.fresh)
		})
	}
}
