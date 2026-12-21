package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestOPT07JSONQueryLiteralBrackets(t *testing.T) {
	const src = `{"chapters":[{"title":"Part [0]","label":"Zero"},{"title":"Part [*]","label":"Star"},{"title":"Part \"[2]\"","label":"Quoted"}]}`
	ctx := context.Background()
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"quoted_numeric", `$.chapters.#(title=="Part [0]").label`, []string{"Zero"}},
		{"quoted_wildcard", `$.chapters.#(title=="Part [*]").label`, []string{"Star"}},
		{"escaped_quotes", `$.chapters.#(title=="Part \"[2]\"").label`, []string{"Quoted"}},
		{"real_index", "$.chapters[0].label", []string{"Zero"}},
		{"real_wildcard", "$.chapters[*].label", []string{"Zero", "Star", "Quoted"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(nil).EvalList(ctx, tc.rule, src)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("result=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("catalog", func(t *testing.T) {
		e := New(nil)
		nodes, err := e.EvalListNodes(ctx, `$.chapters.#(title=="Part [*]")#`, src)
		if err != nil || len(nodes) != 1 {
			t.Fatalf("catalog size=%d err=%v, want 1", len(nodes), err)
		}
		label, err := e.EvalField(ctx, nodes[0], "$.label")
		if err != nil || label != "Star" {
			t.Fatalf("catalog label=%q err=%v", label, err)
		}
	})
}
