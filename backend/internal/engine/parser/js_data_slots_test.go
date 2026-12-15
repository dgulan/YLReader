package parser

import (
	"errors"
	"reflect"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestJSDataSlotsKeepAuthorProgramFixed(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	script := "'章节：{{result}}；{{result}}，完'"
	first, a, err := e.bindJSDataSlots(t.Context(), script, "Meadow", "Meadow")
	if err != nil {
		t.Fatal(err)
	}
	ordinary := "O'Reilly \"卷二\"\\新页\n题记"
	second, b, err := e.bindJSDataSlots(t.Context(), script, ordinary, ordinary)
	if err != nil || first != second || reflect.DeepEqual(a[jsSlotName], b[jsSlotName]) {
		t.Fatalf("program/bindings = %q / %q / %+v / %v", first, second, b, err)
	}
	out, err := e.EvalList(t.Context(), "<js>"+script+"</js>", ordinary)
	want := []string{"章节：" + ordinary + "；" + ordinary + "，完"}
	if err != nil || !reflect.DeepEqual(out, want) {
		t.Fatalf("result = %q, %v; want %q", out, err, want)
	}
}

func TestJSAuthorDataCompatibility(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	for _, c := range []struct{ name, rule, want string }{
		{"result binding", "<js>result + ' chapter'</js>", "Meadow chapter"},
		{"quoted template", "<js>\"{{result}}\" + ' chapter'</js>", "Meadow chapter"},
		{"fixed regex capture", "<js>result.replace(/(Meadow)/, '[$1]')</js>", "[Meadow]"},
		{"ordinary multistage", "<js>result + ' chapter'</js><js>'{{result}} two'</js>", "Meadow chapter two"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := e.EvalField(t.Context(), RuleNode{Kind: NodeText, text: "Meadow"}, c.rule)
			if err != nil || got != c.want {
				t.Fatalf("result = %q, %v; want %q", got, err, c.want)
			}
		})
	}
	nodes, err := e.EvalListNodes(t.Context(), "<js>[{ title: result, sequence: 2 }]</js>", "Meadow")
	if err != nil || len(nodes) != 1 || nodes[0].Kind != NodeJSON {
		t.Fatalf("typed list result: %+v, %v", nodes, err)
	}
	got, err := e.EvalField(t.Context(), nodes[0], "<js>result.title + ' ' + result.sequence</js>")
	if err != nil || got != "Meadow 2" {
		t.Fatalf("typed field result: %q, %v", got, err)
	}
}

func TestJSDataSlotUnsupportedPositions(t *testing.T) {
	// These ordinary author expressions are checked without running a script.
	for _, script := range []string{
		"{{result}} + ' chapter'",
		"({ '{{result}}': ' chapter' })",
		"/{{result}}/",
		"'chapter' /* {{result}} */",
		"String('{{result}}')",
	} {
		if _, _, err := planJSDataSlots(script); !errors.Is(err, sandbox.ErrUnsupportedRule) {
			t.Errorf("%q: expected migration error, got %v", script, err)
		}
	}
}

func TestRuleMakeUpDoesNotRescanOrdinaryData(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	e.SetVariable("title", "{{result}}")
	got, err := e.makeUp(t.Context(), "A:$0 B:@get:{title} C:{{result}}", []string{"{{result}}"})
	if err != nil || got != "A:{{result}} B:{{result}} C:{{result}}" {
		t.Fatalf("ordinary data was not retained: %q, %v", got, err)
	}
}

func TestJSAuthorQuotedAssignmentCompatibility(t *testing.T) {
	e := New(sandbox.New(sandbox.Config{}, nil))
	rule := "<js>let title = 'Draft'; if (!'{{result}}') { title = 'Empty'; } else { title = '书签：{{result}}'; } title;</js>"
	got, err := e.Eval(t.Context(), rule, "Meadow")
	if err != nil || got != "书签：Meadow" {
		t.Fatalf("got %q, %v", got, err)
	}
}
