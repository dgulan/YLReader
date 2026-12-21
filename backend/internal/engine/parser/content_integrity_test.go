package parser

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestContentIntegrityBoundaries(t *testing.T) {
	ctx := context.Background()
	node, err := NewHTMLDocumentNode(`<section><p id="single" data-name="first">A<b>nested</b>B</p><p data-name="second">C</p></section>`)
	if err != nil {
		t.Fatal(err)
	}
	engine := New(sandbox.New(sandbox.Config{}, nil))
	for _, tc := range []struct{ rule, want string }{
		{"aside@html", ""},
		{"aside@textNodes", ""},
		{"aside@ownText", ""},
		{"#single@html", "<p id=\"single\" data-name=\"first\">A<b>nested</b>B</p>"},
		{"#single@textNodes", "A\nB"},
		{"#single@ownText", "AB"},
		{"p@html", "<p id=\"single\" data-name=\"first\">A<b>nested</b>B</p>\n<p data-name=\"second\">C</p>"},
		{"p@textNodes", "A\nB\nC"},
		{"p@ownText", "AB\nC"},
		{"p@text\n@js:result.split('\\n').map(s => '[' + s + ']').join('|')", "[AnestedB]|[C]"},
		{"aside@text\n@js:result === '' ? 'empty' : result", "empty"},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			got, err := engine.EvalContent(ctx, node, tc.rule)
			if got != tc.want || err != nil {
				t.Fatalf("output=%q error=%v, want %q", got, err, tc.want)
			}
		})
	}
	if _, err := engine.EvalContent(ctx, node, "p@text\n@js:throw new Error('fixture')"); !errors.Is(err, sandbox.ErrRuleExecution) {
		t.Fatalf("script error=%v", err)
	}
	if got, err := engine.EvalField(ctx, node, "p@ownText"); got != "AB" || err != nil {
		t.Fatalf("scalar getter=%q error=%v", got, err)
	}
	if got, err := engine.EvalField(ctx, node, "p@data-name"); got != "first" || err != nil {
		t.Fatalf("scalar attribute=%q error=%v", got, err)
	}
	const rule = "p@text\n@js:result"
	if got, err := engine.EvalField(ctx, node, rule); got != "AnestedB" || err != nil {
		t.Fatalf("scalar JS=%q error=%v", got, err)
	}
	if got, err := engine.EvalList(ctx, rule, node.Raw()); !reflect.DeepEqual(got, []string{"AnestedB"}) || err != nil {
		t.Fatalf("list JS=%q error=%v", got, err)
	}
}
