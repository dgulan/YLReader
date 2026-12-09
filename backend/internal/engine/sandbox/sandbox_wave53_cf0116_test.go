package sandbox

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWave53_CF0116_SandboxEvalNullUndefined(t *testing.T) {
	sb := New(Config{}, nil)

	t.Run("null_without_result_var", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "null", nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(null, nil) = %q, want empty string", got)
		}
	})

	t.Run("undefined_without_result_var", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "undefined", nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(undefined, nil) = %q, want empty string", got)
		}
	})

	t.Run("empty_if_branch_without_result_var", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "if (false) { 'author' }", nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(empty if-branch, nil) = %q, want empty string", got)
		}
	})

	t.Run("null_with_preset_result_var", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "null", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(null, {result:raw-html}) = %q, want empty string", got)
		}
	})

	t.Run("assign_result_null_with_preset_result", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "result = null", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(result = null) = %q, want empty string", got)
		}
	})

	t.Run("assign_result_undefined_with_preset_result", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "result = undefined", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(result = undefined) = %q, want empty string", got)
		}
	})

	t.Run("assign_result_null_then_void_stmt", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "result = null; java.log('noop');", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(result = null; java.log) = %q, want empty string", got)
		}
	})

	t.Run("assign_result_undefined_then_void_stmt", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "result = undefined; java.log('noop');", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != "" {
			t.Fatalf("Eval(result = undefined; java.log) = %q, want empty string", got)
		}
	})

	t.Run("eval_value_null_with_preset_result_var", func(t *testing.T) {
		got, err := sb.EvalValue(t.Context(), "null", map[string]any{"result": "raw-html"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got != nil {
			t.Fatalf("EvalValue(null, {result:raw-html}) = %#v, want nil", got)
		}
	})

	t.Run("control_literal_string_null", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "'null'", nil)
		if err != nil || got != "null" {
			t.Fatalf("Eval('null') = %q, %v; want %q", got, err, "null")
		}
	})

	t.Run("control_literal_string_undefined", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "'undefined'", nil)
		if err != nil || got != "undefined" {
			t.Fatalf("Eval('undefined') = %q, %v; want %q", got, err, "undefined")
		}
	})

	t.Run("control_empty_string", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "''", nil)
		if err != nil || got != "" {
			t.Fatalf("Eval('') = %q, %v; want empty string", got, err)
		}
	})

	t.Run("control_number_zero", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "0", nil)
		if err != nil || got != "0" {
			t.Fatalf("Eval(0) = %q, %v; want %q", got, err, "0")
		}
	})

	t.Run("control_boolean_false", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "false", nil)
		if err != nil || got != "false" {
			t.Fatalf("Eval(false) = %q, %v; want %q", got, err, "false")
		}
	})

	t.Run("control_other_valid_scalars", func(t *testing.T) {
		for _, tc := range []struct {
			script string
			want   string
		}{
			{"true", "true"},
			{"42", "42"},
			{"'ok'", "ok"},
		} {
			got, err := sb.Eval(t.Context(), tc.script, nil)
			if err != nil || got != tc.want {
				t.Fatalf("Eval(%s) = %q, %v; want %q", tc.script, got, err, tc.want)
			}
		}
	})

	t.Run("control_result_assignment_with_trailing_void", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "result = 'kept'; java.log('done');", map[string]any{"result": "raw"})
		if err != nil || got != "kept" {
			t.Fatalf("Eval(result='kept'; java.log) = %q, %v; want %q", got, err, "kept")
		}
	})

	t.Run("control_undefined_falls_back_to_preset_result", func(t *testing.T) {
		got, err := sb.Eval(t.Context(), "var ignored = 1;", map[string]any{"result": "raw-pass-through"})
		if err != nil || got != "raw-pass-through" {
			t.Fatalf("Eval(var ignored=1) = %q, %v; want %q", got, err, "raw-pass-through")
		}
	})

	t.Run("control_eval_value_null_without_result", func(t *testing.T) {
		got, err := sb.EvalValue(t.Context(), "null", nil)
		if err != nil || got != nil {
			t.Fatalf("EvalValue(null, nil) = %#v, %v; want nil", got, err)
		}
	})

	t.Run("control_syntax_and_throw_errors", func(t *testing.T) {
		if _, err := sb.Eval(t.Context(), "invalid(", nil); !errors.Is(err, ErrRuleExecution) {
			t.Fatalf("syntax error = %v, want ErrRuleExecution", err)
		}
		if _, err := sb.Eval(t.Context(), "throw new Error('boom')", nil); !errors.Is(err, ErrRuleExecution) {
			t.Fatalf("throw error = %v, want ErrRuleExecution", err)
		}
	})

	t.Run("control_canceled_context_and_result_getter_timeout", func(t *testing.T) {
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := sb.Eval(canceled, "null", nil); !errors.Is(err, ErrSandboxTimeout) {
			t.Fatalf("canceled Eval = %v, want ErrSandboxTimeout", err)
		}
		shortSB := New(Config{ScriptTimeout: 40 * time.Millisecond}, nil)
		if _, err := shortSB.Eval(t.Context(), `Object.defineProperty(globalThis,"result",{get(){while(true){}}}); undefined`, nil); !errors.Is(err, ErrSandboxTimeout) {
			t.Fatalf("result getter timeout = %v, want ErrSandboxTimeout", err)
		}
	})
}
