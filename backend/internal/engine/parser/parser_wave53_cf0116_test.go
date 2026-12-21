package parser

import (
	"errors"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestWave53_CF0116_ParserConsumersNullUndefined(t *testing.T) {
	const htmlFixture = `<div class="book"><span class="title">Book</span></div>`
	const jsonFixture = `{"name":"Book","author":null,"coverUrl":null}`

	e := newTestEngine()
	htmlNode, err := NewHTMLDocumentNode(htmlFixture)
	if err != nil {
		t.Fatalf("NewHTMLDocumentNode: %v", err)
	}
	jsonNode := RuleNode{Kind: NodeJSON, raw: []byte(jsonFixture)}

	t.Run("evalfield_json_null_optional_author", func(t *testing.T) {
		got, err := e.EvalField(t.Context(), jsonNode, "@js:result.author")
		if err != nil {
			t.Fatalf("EvalField error: %v", err)
		}
		if got != "" {
			t.Fatalf("EvalField(json, @js:result.author) = %q, want empty string", got)
		}
	})

	t.Run("evalfield_html_assign_result_null_author", func(t *testing.T) {
		got, err := e.EvalField(t.Context(), htmlNode, "@js:result = null")
		if err != nil {
			t.Fatalf("EvalField error: %v", err)
		}
		if got != "" {
			t.Fatalf("EvalField(html, @js:result = null) = %q, want empty string", got)
		}
	})

	t.Run("evalfield_html_assign_result_undefined_intro", func(t *testing.T) {
		got, err := e.EvalField(t.Context(), htmlNode, "@js:result = undefined")
		if err != nil {
			t.Fatalf("EvalField error: %v", err)
		}
		if got != "" {
			t.Fatalf("EvalField(html, @js:result = undefined) = %q, want empty string", got)
		}
	})

	t.Run("evalnexturl_js_returns_null_no_fake_url", func(t *testing.T) {
		got, err := e.EvalNextURL(t.Context(), "@js:null", "<html><body>page</body></html>")
		if err != nil {
			t.Fatalf("EvalNextURL error: %v", err)
		}
		if got != "" {
			t.Fatalf("EvalNextURL(@js:null) = %q, want empty string", got)
		}
	})

	t.Run("evalnexturl_js_assign_result_undefined_no_fake_url", func(t *testing.T) {
		got, err := e.EvalNextURL(t.Context(), "@js:result = undefined", "<html><body>page</body></html>")
		if err != nil {
			t.Fatalf("EvalNextURL error: %v", err)
		}
		if got != "" {
			t.Fatalf("EvalNextURL(@js:result = undefined) = %q, want empty string", got)
		}
	})

	t.Run("eval_template_interpolation_null_no_fake_literal", func(t *testing.T) {
		gotNull, err := e.Eval(t.Context(), "/author/{{null}}", "raw-body")
		if err != nil {
			t.Fatalf("Eval(/author/{{null}}) error: %v", err)
		}
		if gotNull != "/author/" {
			t.Fatalf("Eval(/author/{{null}}) = %q, want %q", gotNull, "/author/")
		}
		gotUndef, err := e.Eval(t.Context(), "/author/{{result = undefined}}", "raw-body")
		if err != nil {
			t.Fatalf("Eval(/author/{{result = undefined}}) error: %v", err)
		}
		if gotUndef != "/author/" {
			t.Fatalf("Eval(/author/{{result = undefined}}) = %q, want %q", gotUndef, "/author/")
		}
	})

	t.Run("eval_listnodes_js_returns_null_empty_list", func(t *testing.T) {
		nodes, err := e.EvalListNodes(t.Context(), "@js:null", "raw-body")
		if err != nil {
			t.Fatalf("EvalListNodes(@js:null) error: %v", err)
		}
		if len(nodes) != 0 {
			t.Fatalf("EvalListNodes(@js:null) len = %d (%v), want 0", len(nodes), nodes)
		}
	})

	t.Run("control_evalfield_literal_string_null", func(t *testing.T) {
		got, err := e.EvalField(t.Context(), htmlNode, "@js:'null'")
		if err != nil || got != "null" {
			t.Fatalf("EvalField(@js:'null') = %q, %v; want %q", got, err, "null")
		}
	})

	t.Run("control_evalfield_literal_string_undefined", func(t *testing.T) {
		got, err := e.EvalField(t.Context(), htmlNode, "@js:'undefined'")
		if err != nil || got != "undefined" {
			t.Fatalf("EvalField(@js:'undefined') = %q, %v; want %q", got, err, "undefined")
		}
	})

	t.Run("control_evalfield_zero_and_false", func(t *testing.T) {
		gotZero, err := e.EvalField(t.Context(), htmlNode, "@js:0")
		if err != nil || gotZero != "0" {
			t.Fatalf("EvalField(@js:0) = %q, %v; want %q", gotZero, err, "0")
		}
		gotFalse, err := e.EvalField(t.Context(), htmlNode, "@js:false")
		if err != nil || gotFalse != "false" {
			t.Fatalf("EvalField(@js:false) = %q, %v; want %q", gotFalse, err, "false")
		}
	})

	t.Run("control_evalfield_valid_metadata_and_nexturl", func(t *testing.T) {
		validJSON := RuleNode{Kind: NodeJSON, raw: []byte(`{"name":"Book","author":"AuthorA"}`)}
		gotAuthor, err := e.EvalField(t.Context(), validJSON, "@js:result.author")
		if err != nil || gotAuthor != "AuthorA" {
			t.Fatalf("EvalField(valid author) = %q, %v; want %q", gotAuthor, err, "AuthorA")
		}
		gotNext, err := e.EvalNextURL(t.Context(), "@js:'/page/2'", "<html></html>")
		if err != nil || gotNext != "/page/2" {
			t.Fatalf("EvalNextURL(valid) = %q, %v; want %q", gotNext, err, "/page/2")
		}
	})

	t.Run("control_eval_with_trace_error_preserved", func(t *testing.T) {
		got, steps, err := e.EvalWithTrace(t.Context(), "content", "@js:invalid(", "in", 64)
		if got != "" || !errors.Is(err, sandbox.ErrRuleExecution) || len(steps) != 1 || steps[0].ErrorCode != "rule_execution_failed" {
			t.Fatalf("EvalWithTrace error control = (%q, %+v, %v)", got, steps, err)
		}
	})

	t.Run("control_cf0096_persistent_result_not_polluted", func(t *testing.T) {
		eng := newTestEngine()
		eng.SetVariable("result", "persistent-sentinel")
		if _, err := eng.EvalField(t.Context(), htmlNode, "@js:result = null"); err != nil {
			t.Fatalf("EvalField null err: %v", err)
		}
		if _, err := eng.EvalField(t.Context(), htmlNode, "@js:result = undefined"); err != nil {
			t.Fatalf("EvalField undefined err: %v", err)
		}
		if stored := eng.GetVariable("result"); stored != "persistent-sentinel" {
			t.Fatalf("persistent result polluted: got %q, want %q", stored, "persistent-sentinel")
		}
	})
}
