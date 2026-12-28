package parser

import (
	"strings"
	"testing"
	"yreader/backend/internal/engine/sandbox"
)

func TestFixAuditP1_1EmptyLiteral(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	for _, rule := range []string{"@get:{missing}", `{{""}}`, "@get:{missing}##secret##replacement"} {
		got, err := e.Eval(t.Context(), rule, "secret original page")
		if err != nil || got != "" {
			t.Errorf("%s leaked %q %v", rule, got, err)
		}
	}
	got, err := e.Eval(t.Context(), "##secret##replacement", "secret original page")
	if err != nil || got != "replacement original page" {
		t.Fatalf("pure replacement %q %v", got, err)
	}
}
func TestFixAuditP2_4LeadingPutJSON(t *testing.T) {
	n, err := NewReadingDocumentNode("@put:{id:$.id}$.content", `{"id":"001","content":"chapter"}`)
	if err != nil || n.Kind != NodeJSON {
		t.Fatalf("kind %v err=%v", n.Kind, err)
	}
	got, err := New(nil).EvalContent(t.Context(), n, "@put:{id:$.id}$.content")
	if err != nil || got != "chapter" {
		t.Fatalf("content %q %v", got, err)
	}
}
func TestFixAuditP2_5DynamicSelectors(t *testing.T) {
	e := New(nil)
	e.SetVariable("cls", "chapter")
	for _, r := range []string{"@css:.@get:{cls}@text", "@@.@get:{cls}@text", "@xpath://p[@class='@get:{cls}']/text()", "//p[@class='@get:{cls}']/text()"} {
		got, err := e.Eval(t.Context(), r, `<p class="chapter">正文</p>`)
		if err != nil || got != "正文" {
			t.Errorf("%s -> %q %v", r, got, err)
		}
	}
	e.SetVariable("key", "name")
	got, err := e.Eval(t.Context(), "@json:$.@get:{key}", `{"name":"book"}`)
	if err != nil || got != "book" {
		t.Errorf("json -> %q %v", got, err)
	}
	for _, r := range []string{"https://fixture.invalid/{{$.id}}", "/book/{{$.id}}.html", "prefix_{{$.id}}"} {
		node := RuleNode{Kind: NodeJSON, raw: []byte(`{"id":"42"}`)}
		got, err := e.EvalField(t.Context(), node, r)
		if err != nil || !strings.Contains(got, "42") {
			t.Errorf("literal %s -> %q %v", r, got, err)
		}
	}
}
func TestFixAuditP2_6MultiGetter(t *testing.T) {
	e := New(nil)
	n, err := NewHTMLDocumentNode(`<div><a>empty</a><a href="/right">target</a><p>one</p><p>two</p></div>`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.EvalField(t.Context(), n, "a@href")
	if err != nil || got != "/right" {
		t.Errorf("later href %q %v", got, err)
	}
	a, err := e.EvalContent(t.Context(), n, "p@all")
	b, e2 := e.EvalContent(t.Context(), n, "@css:p@all")
	if err != nil || e2 != nil || a != b || !strings.Contains(a, "two") {
		t.Errorf("all mismatch plain=%q explicit=%q %v %v", a, b, err, e2)
	}
}
func TestFixAuditP2_7JSASI(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	for _, r := range []string{`<js>var x = 1
"{{1+1}}"</js>`, `<js>function f(){return"{{1+1}}"};f()</js>`} {
		got, err := e.Eval(t.Context(), r, "")
		if err != nil || got != "2" {
			t.Errorf("ASI %q %v", got, err)
		}
	}
}
func TestFixAuditP2_8ParenthesizedIdentifier(t *testing.T) {
	for _, k := range []string{"(id)", "((id))"} {
		got, ok := fastPath(k, map[string]any{"id": "00123"})
		if !ok || got != "00123" {
			t.Errorf("%s = %q %v", k, got, ok)
		}
	}
	if got, ok := fastPath("(id)+1", map[string]any{"id": "00123"}); ok {
		t.Errorf("string addition must use JS: %q", got)
	}
	e := newTestEngine()
	e.SetVariable("id", "00123")
	if got, err := e.Eval(t.Context(), "{{(id)+1}}", ""); err != nil || got != "001231" {
		t.Errorf("concatenation %q %v", got, err)
	}
	e.SetVariableAny("id", 123)
	if got, err := e.Eval(t.Context(), "{{(id)+1}}", ""); err != nil || got != "124" {
		t.Errorf("numeric %q %v", got, err)
	}
}
