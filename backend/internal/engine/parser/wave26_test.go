package parser

import (
	"context"
	"errors"
	"testing"
	"time"

	"yreader/backend/internal/engine/sandbox"
)

func TestWave26CF0092Identifiers(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"leading_zeros", "0042", "0042"}, {"precision", "9007199254740993", "9007199254740993"},
		{"exponent", "1e5", "1e5"}, {"separator", "1_000", "1_000"}, {"infinity", "inf", "inf"}, {"nan", "nan", "nan"},
		{"mixed_case", "Ab42Z", "Ab42Z"}, {"empty", "", ""}, {"number", 42.5, "42.5"}, {"boolean", false, "false"},
	}
	var calls int
	sb := sandbox.New(sandbox.Config{OnEvaluation: func(error) { calls++ }}, nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := New(sb)
			e.SetVariableAny("id", tc.value)
			control, err := sb.Eval(t.Context(), "String(id)", map[string]any{"id": tc.value})
			if err != nil || control != tc.want {
				t.Fatalf("sandbox control=%q, %v want=%q", control, err, tc.want)
			}
			calls = 0
			got, err := e.Eval(t.Context(), "{{id}}", "")
			if got != control || err != nil {
				t.Errorf("bare=%q, %v want=%q (sandbox calls %d)", got, err, control, calls)
			}
			node := RuleNode{Kind: NodeJSON, raw: []byte("{}")}
			got, err = e.EvalField(t.Context(), node, "/book/{{id}}")
			if got != "/book/"+control || err != nil {
				t.Errorf("URL=%q, %v want=%q", got, err, "/book/"+control)
			}
			got, err = e.Eval(t.Context(), "@get:{id}", "")
			if got != control || err != nil {
				t.Errorf("@get=%q, %v want=%q", got, err, control)
			}
			if tc.name == "leading_zeros" && calls != 0 {
				t.Errorf("sandbox calls=%d want=0", calls)
			}
		})
	}
	e := New(sb)
	e.SetVariable("a", "3")
	e.SetVariable("b", "4")
	if got, err := e.Eval(t.Context(), "{{a+b}}", ""); got != "34" || err != nil {
		t.Errorf("string addition=%q, %v want=34", got, err)
	}
	e = New(nil)
	e.SetVariableAny("a", 3)
	e.SetVariableAny("b", 4)
	if got, err := e.Eval(t.Context(), "{{a+b}}", ""); got != "7" || err != nil {
		t.Errorf("numeric arithmetic=%q, %v want=7", got, err)
	}

}

func TestWave26CF0096Scalar(t *testing.T) {
	e := newTestEngine()
	for _, preset := range []string{"persistent-sentinel", ""} {
		e.SetVariable("result", preset)
		for _, tc := range []struct{ name, rule, input, want string }{
			{"template", "<js>result + '-step'</js>{{result}}", "input", "input-step"},
			{"js", ".value@text@js:result + '-step'", "<span class=\"value\">selected</span>", "selected-step"},
			{"single", "@js:result", "input", "input"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := e.Eval(t.Context(), tc.rule, tc.input)
				if got != tc.want || err != nil {
					t.Errorf("preset=%q input=%q got=%q err=%v want=%q", preset, tc.input, got, err, tc.want)
				}
				if stored, ok := e.vars["result"]; !ok || stored != preset {
					t.Errorf("persistent result=%#v/%v want=%q/present", stored, ok, preset)
				}
			})
		}
	}
	t.Run("list_js_pipeline", func(t *testing.T) {
		e.SetVariable("result", "persistent-sentinel")
		nodes, err := e.EvalListNodes(t.Context(), "<js>result + '-step'</js>@js:[result]", "input")
		if err != nil || len(nodes) != 1 || nodes[0].Text() != "input-step" {
			t.Errorf("list nodes=%v err=%v want one node input-step", nodes, err)
		}
		if got := e.GetVariable("result"); got != "persistent-sentinel" {
			t.Errorf("list stored=%q", got)
		}
	})
	e.ResetVars()
	if got, err := e.Eval(t.Context(), "@js:result", "fresh"); got != "fresh" || err != nil {
		t.Fatalf("fresh=%q, %v", got, err)
	}
}

func TestWave26CF0096NodeJSON(t *testing.T) {
	e := newTestEngine()
	nodes, err := e.EvalListNodes(t.Context(), "$[*]", "[{\"name\":\"first\"},{\"name\":\"second\"}]")
	if err != nil || len(nodes) != 2 {
		t.Fatalf("node fixture: %d nodes, %v", len(nodes), err)
	}
	for _, tc := range []struct{ name, rule, prefix, suffix string }{
		{"single", "@js:result.name", "", ""},
		{"js_chain", "@js:result.name@js:typeof result + ':' + result", "string:", ""},
		{"template_chain", "<js>result.name</js>{{result}}", "", ""},
		{"selector_then_js", "$.name@js:result + '-js'", "", "-js"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.SetVariable("result", "persistent-sentinel")
			for i, name := range []string{"first", "second"} {
				want := tc.prefix + name + tc.suffix
				got, err := e.EvalField(t.Context(), nodes[i], tc.rule)
				if got != want || err != nil {
					t.Errorf("node %d: got %q, %v want %q", i, got, err, want)
				}
				if got := e.GetVariable("result"); got != "persistent-sentinel" {
					t.Errorf("node %d: stored=%q", i, got)
				}
			}
		})
	}
	for _, state := range []struct {
		name   string
		value  any
		exists bool
	}{
		{"absent", nil, false}, {"empty", "", true}, {"present_nil", nil, true}, {"present", "persistent-sentinel", true},
	} {
		t.Run("restore_"+state.name, func(t *testing.T) {
			e.ResetVars()
			if state.exists {
				e.SetVariableAny("result", state.value)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			for _, tc := range []struct {
				name string
				ctx  context.Context
				rule string
				want error
			}{
				{"success", t.Context(), "@js:result.name", nil},
				{"error", t.Context(), "@js:result.name@js:invalid(", sandbox.ErrRuleExecution},
				{"canceled", canceled, "@js:result.name", context.Canceled},
			} {
				got, err := e.EvalField(tc.ctx, nodes[0], tc.rule)
				if !errors.Is(err, tc.want) || (tc.want == nil && got != "first") {
					t.Errorf("%s: %q, %v want error %v", tc.name, got, err, tc.want)
				}
				if stored, ok := e.vars["result"]; ok != state.exists || stored != state.value {
					t.Errorf("%s: stored=%#v/%v want=%#v/%v", tc.name, stored, ok, state.value, state.exists)
				}
			}
		})
	}
}

func TestWave26CF0104PutPrefix(t *testing.T) {
	data := "{\"id\":\"id-42\",\"title\":\"Title\"}"
	body := "<section><h1>First</h1><h2>Second</h2><div class=\"body\">Body</div><a data-tag='},\"Q'>Escaped</a></section>"
	for _, tc := range []struct {
		name, rule, input, want string
		vars                    map[string]string
	}{
		{"json", "@put:{id:$.id}$.title", data, "Title", map[string]string{"id": "id-42"}},
		{"xpath", "@put:{x://a}//b", "<root><a>A</a><b>B</b></root>", "B", map[string]string{"x": "A"}},
		{"selector_comma", "@put:{t:h1,h2@text}.body@text", body, "Body", map[string]string{"t": "First\nSecond"}},
		{"multi", "@put:{id:$.id,t:$.title}@json:$.title", data, "Title", map[string]string{"id": "id-42", "t": "Title"}},
		{"quoted_selector", "@put:{\"v\":\"a[data-tag='},\\\"Q']@text\"}@css:.body@text", body, "Body", map[string]string{"v": "Escaped"}},
		{"nested_selector", "@put:{v://a[contains(@data-tag, ',')]/text(),t:.body@text}.body@text", body, "Body", map[string]string{"v": "Escaped", "t": "Body"}},
		{"template", "@put:{id:{{$.id}}}$.title", data, "Title", map[string]string{"id": "id-42"}},
		{"simple", "@put:{v:h1@text}.body@text", body, "Body", map[string]string{"v": "First"}},
		{"non_prefix", ".body@text@put:{v:h1@text}", body, "Body", map[string]string{"v": "First"}},
		{"plain", "$.title", data, "Title", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEngine()
			got, err := e.Eval(t.Context(), tc.rule, tc.input)
			if got != tc.want || err != nil {
				t.Errorf("main=%q err=%v want=%q", got, err, tc.want)
			}
			for name, want := range tc.vars {
				if got := e.GetVariable(name); got != want {
					t.Errorf("variable %s=%q want=%q", name, got, want)
				}
			}
		})
	}
}

func TestWave26CF0105Trace(t *testing.T) {
	const failure = "rule_execution_failed"
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		name, rule, result, code string
		ctx                      context.Context
		err                      error
		count                    int
	}{
		{"later_template_error", "<js>'first'</js>{{invalid(}}", "", failure, ctx, sandbox.ErrRuleExecution, 2},
		{"first_template_error", "{{invalid(}}", "", failure, ctx, sandbox.ErrRuleExecution, 1},
		{"later_non_template_error", "<js>'first'</js>@js:invalid(", "", failure, ctx, sandbox.ErrRuleExecution, 2},
		{"success", "<js>'first'</js>{{result}}", "first", "", ctx, nil, 2},
		{"empty", ".missing@text", "", "", ctx, nil, 1},
		{"canceled", "{{result}}", "", failure, canceled, context.Canceled, 1},
		{"deadline", "{{result}}", "", failure, expired, context.DeadlineExceeded, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEngine()
			got, steps, err := e.EvalWithTrace(tc.ctx, "content", tc.rule, "input", 64)
			if got != tc.result || !errors.Is(err, tc.err) {
				t.Errorf("result=%q err=%v want=%q, %v", got, err, tc.result, tc.err)
			}
			if len(steps) != tc.count {
				t.Fatalf("steps=%+v want length=%d", steps, tc.count)
			}
			if tc.count == 2 && (steps[0].Index != 1 || steps[0].OutputPreview != "first" || steps[0].ErrorCode != "") {
				t.Errorf("first successful step=%+v", steps[0])
			}
			last := steps[len(steps)-1]
			if last.Index != tc.count || last.Phase != "content" || last.ErrorCode != tc.code ||
				(tc.err != nil && (last.Hit || last.OutputItems != 0 || last.OutputPreview != "")) {
				t.Errorf("last=%+v want index=%d code=%q", last, tc.count, tc.code)
			}
			if tc.name == "later_template_error" && (last.Mode != "template" || last.Expr != "{{invalid(}}" || last.InputDigest != inputDigest("first")) {
				t.Errorf("failed template metadata=%+v", last)
			}
		})
	}
	t.Run("controlled_template_timing", func(t *testing.T) {
		var measured time.Duration
		e := New(sandbox.New(sandbox.Config{OnEvaluation: func(error) {
			begin := time.Now()
			timer := time.NewTimer(20 * time.Millisecond)
			<-timer.C
			measured = time.Since(begin)
		}}, nil))
		got, steps, err := e.EvalWithTrace(ctx, "content", "{{String('timed')}}", "input", 64)
		if err != nil || got != "timed" || len(steps) != 1 || measured < 20*time.Millisecond {
			t.Fatalf("timing control=%q, %+v, %v, callback=%v", got, steps, err, measured)
		}
		if steps[0].ElapsedMs < int(measured.Milliseconds()) {
			t.Errorf("template elapsed=%dms excludes measured callback=%v", steps[0].ElapsedMs, measured)
		}
	})
}
