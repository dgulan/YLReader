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

const w65c0168Target = "W65-LOCAL-SYNTHETIC-OBSERVATION"
const w65c0168Reader = "W65-SYNTH-GET-ONLY"

// Data maps are prepared before observation. The replacement stream is an
// independently precomputed observation, never a write or state transition.
type w65c0168Records struct {
	first      map[string][]byte
	substitute map[string]w65c0168Edge
}
type w65c0168Edge struct {
	at    int
	bytes []byte
	err   error
}
type w65c0168GetOnly struct {
	src w65c0168Records
	n   map[string]int
}

func (r *w65c0168GetOnly) Get(ctx context.Context, k string) (io.ReadCloser, error) {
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
type w65c0168CLI struct {
	*w65c0168GetOnly
	closed bool
}

func (r *w65c0168CLI) Close() error { r.closed = true; return nil }
func w65c0168Hash(b []byte) string  { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }
func w65c0168Encode(x any) []byte {
	b, e := json.Marshal(x)
	if e != nil {
		panic(e)
	}
	return b
}
func w65c0168Decode(b []byte) map[string]any {
	var m map[string]any
	if e := json.Unmarshal(b, &m); e != nil {
		panic(e)
	}
	return m
}
func w65c0168Edit(d map[string][]byte, k string, f func(map[string]any)) {
	m := w65c0168Decode(d[k])
	f(m)
	d[k] = w65c0168Encode(m)
}
func w65c0168Plain(d map[string][]byte, p string) {
	delete(d, p+"handover-review.json")
	delete(d, p+"handover-registration.json")
}
func w65c0168Log(t *testing.T, x any) { t.Helper(); t.Logf("W65_OBS %s", w65c0168Encode(x)) }
func w65c0168NoAuthority(t *testing.T, m map[string]any) {
	t.Helper()
	for k, v := range m {
		if child, ok := v.(map[string]any); ok {
			w65c0168NoAuthority(t, child)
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
func w65c0168CheckRoot(t *testing.T) string {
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
func w65c0168Observe(t *testing.T, which, id string, src w65c0168Records, now time.Time) map[string]any {
	t.Helper()
	root := w65c0168CheckRoot(t)
	original := w65c0168Hash(w65c0168Encode(src.first))
	got := map[string]any{}
	for _, format := range []string{"json", "text"} {
		reader := &w65c0168CLI{w65c0168GetOnly: &w65c0168GetOnly{src: src, n: map[string]int{}}}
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
		m := map[string]any{"entry": which, "format": format, "exit": code, "reader": w65c0168Reader, "target": w65c0168Target, "get_count": 0}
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
			w65c0168NoAuthority(t, r)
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
		w65c0168Log(t, m)
	}
	if w65c0168Hash(w65c0168Encode(src.first)) != original {
		t.Fatal("frozen synthetic input mutated")
	}
	return got
}
func w65c0168Eq(t *testing.T, obs map[string]any, key, want string) {
	t.Helper()
	if obs[key] != want {
		t.Errorf("contract %s: got %v, want %s", key, obs[key], want)
	}
}

func w65c0168Want(t *testing.T, m map[string]any, exit int, text ...string) {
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
func w65c0168Report(r map[string][]byte, id string, now time.Time, behavior bool) map[string]any {
	p := "operations/" + id + "/"
	state := w65c0168Decode(r[p+"state.json"])
	var a [8][3]string
	for i, part := range []string{"dispatch", "response", "logout"} {
		if b := r[p+"behavior-actions/0/"+part+".json"]; b != nil {
			a[0][i] = w65c0168Hash(b)
		}
	}
	ctrl := [3]string{w65c0168Hash(r[p+"state.json"]), w65c0168Hash(r[p+"attempt.json"]), w65c0168Hash(r[p+"publication.json"])}
	hex := func(c string) string { return strings.Repeat(c, 64) }
	consent, target, runtime := "00000000-0000-4000-8000-000000000099", state["owner_id"], hex("2")
	if behavior {
		intent := w65c0168Decode(r[p+"behavior-intent.json"])
		consent = intent["consent_id"].(string)
		target = intent["target_instance_id"]
		runtime = intent["runtime_config_revision_sha256"].(string)
	}
	d := w65c0168Hash(w65c0168Encode(struct {
		Control [3]string    `json:"control"`
		Intent  string       `json:"intent"`
		Actions [8][3]string `json:"actions"`
	}{ctrl, w65c0168Hash(r[p+"behavior-intent.json"]), a}))
	checks := []map[string]string{}
	for _, n := range strings.Fields("schema_ledger database_identity database_role published_objects header_keyring redis_isolation sessions_revoked tasks_disabled credential_preflight https_login_logout old_token_http_rejection reader_roundtrip") {
		checks = append(checks, map[string]string{"id": n, "status": "pass"})
	}
	return map[string]any{
		"report_format": "ylreader-bound-behavior-review", "report_version": 1, "profile": "bound-https-account-verification-v1", "scope": "localfs-bound-https-account-review",
		"status": "complete", "operation_id": id, "backup_id": state["backup_id"], "consent_id": consent, "plan_digest": state["plan_digest"], "package_sha256": hex("b"), "manifest_sha256": hex("c"), "target_instance_id": target,
		"target_storage_fingerprint": hex("d"), "publication_tree_fingerprint": hex("e"), "observed_generation": state["generation"], "operation_record_sha256": ctrl[0], "attempt_record_sha256": ctrl[1], "publication_record_sha256": ctrl[2],
		"target_identity":        map[string]string{"database_identity_sha256": hex("1"), "runtime_config_revision_sha256": runtime, "redis_identity_sha256": hex("3")},
		"tls_certificate_sha256": hex("4"), "behavior_ledger_sha256": d, "account_count": 1, "session_count": 1,
		"started_at": now, "finished_at": now, "expires_at": now.Add(30 * time.Second), "checks": checks, "execution_authorized": false, "ready_for_cutover": false, "deployment_authorized": false,
	}
}
func TestW65Target0168(t *testing.T) {
	for _, name := range []string{"bound_correct", "absent", "read_failed", "registration_corrupt", "report_observed_then_absent", "valid_generation_advance"} {
		t.Run(name, func(t *testing.T) {
			r, id, clock := behaviorCommandFixture()
			p := "operations/" + id + "/"
			b := p + "behavior-account-review.json"
			now := clock()
			w65c0168Plain(r.data, p)
			report := w65c0168Report(r.data, id, now, true)
			fault := map[string]w65c0168Edge{}
			switch name {
			case "read_failed":
				fault[b] = w65c0168Edge{2, nil, errors.New("synthetic read error")}
			case "registration_corrupt":
				r.data[p+"handover-registration.json"] = []byte("{}")
			case "report_observed_then_absent":
				fault[b] = w65c0168Edge{2, nil, storage.ErrNotFound}
			case "valid_generation_advance":
				previous := w65c0168Hash(r.data[p+"state.json"])
				bd := w65c0168Hash(w65c0168Encode(report))
				next := now.Add(time.Second)
				w65c0168Edit(r.data, p+"state.json", func(m map[string]any) {
					m["generation"] = m["generation"].(float64) + 1
					m["updated_at"] = next
					m["heartbeat_at"] = next
				})
				state := w65c0168Decode(r.data[p+"state.json"])
				r.data[p+"handover-registration.json"] = w65c0168Encode(map[string]any{"registration_format": "ylreader-handover-registration", "registration_version": 1, "scope": "bound-behavior-review-registration", "operation_id": id, "backup_id": state["backup_id"], "owner_id": state["owner_id"], "plan_digest": state["plan_digest"], "report_sha256": bd, "base_state_sha256": previous, "base_generation": report["observed_generation"], "next_state_sha256": w65c0168Hash(r.data[p+"state.json"]), "next_generation": state["generation"], "recorded_at": next, "state": "registered", "ready_for_cutover": false, "deployment_authorized": false})
				now = next
			}
			if name != "absent" {
				r.data[b] = w65c0168Encode(report)
			}
			got := w65c0168Observe(t, "behavior-status", id, w65c0168Records{r.data, fault}, now)
			bound := got["bound_behavior_review"].(map[string]any)
			type expected struct {
				top, report, presence, label string
				legacy, counts               bool
				known                        float64
				exit                         int
			}
			x := map[string]expected{
				"bound_correct":               {"responses_observed", "complete_unregistered", "observed_present", "存在", true, true, 1, 0},
				"absent":                      {"responses_observed", "absent", "observed_absent", "不存在", false, true, 1, 0},
				"read_failed":                 {"responses_observed", "unavailable", "unknown", "未知", false, true, 1, 4},
				"registration_corrupt":        {"responses_observed", "unavailable", "observed_present", "存在", false, true, 1, 4},
				"report_observed_then_absent": {"changed", "changed", "unknown", "未知", false, false, 0, 4},
				"valid_generation_advance":    {"stale", "complete_registered", "observed_present", "存在", true, true, 1, 4},
			}[name]
			w65c0168Eq(t, got, "status", x.top)
			w65c0168Eq(t, bound, "status", x.report)
			w65c0168Eq(t, bound, "presence_observation", x.presence)
			if bound["present"] != x.legacy || got["counts_observed"] != x.counts || got["known_session_records"] != x.known || got["dispatch_records"] != x.known || got["logout_response_claims"] != x.known {
				t.Errorf("legacy presence/counts contract: report=%v observed=%v counts=[%v,%v,%v]", bound["present"], got["counts_observed"], got["dispatch_records"], got["known_session_records"], got["logout_response_claims"])
			}
			w65c0168Want(t, got, x.exit, "通用报告存在: "+x.label)
			if !x.counts {
				w65c0168Want(t, got, x.exit, "派发记录: 未观察/不可用", "已知会话记录: 未观察/不可用", "登出响应声明: 未观察/不可用")
			} else {
				w65c0168Want(t, got, x.exit, "已知会话记录: 1")
			}
		})
	}
}
