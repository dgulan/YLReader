package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestResumeCSSWildcardNotInsideAttribute(t *testing.T) {
	e := New(nil)
	const content = `<main>
	<span data-label="route[*]">Literal star</span>
	<span data-label="route">Bare label</span>
	<span data-label="other">Other</span>
	</main>`
	for _, c := range []struct {
		name, rule string
		want       []string
	}{
		{"wildcard-suffix", "span[*]", []string{"Literal star", "Bare label", "Other"}},
		{"plain-attribute", `span[data-label="route"]`, []string{"Bare label"}},
		{"literal-attribute", `span[data-label="route[*]"]`, []string{"Literal star"}},
		{"literal-with-wildcard", `span[data-label='route[*]'][*]`, []string{"Literal star"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			nodes, err := e.EvalListNodes(context.Background(), c.rule, content)
			if err != nil {
				t.Fatal(err)
			}
			out := make([]string, 0, len(nodes))
			for _, n := range nodes {
				out = append(out, n.Text())
			}
			if !reflect.DeepEqual(out, c.want) {
				t.Errorf("CSS selector lost attribute literal: got %q want %q", out, c.want)
			}
		})
	}
}
