package parser

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestOPT07JSONQueryLiteralDots(t *testing.T) {
	const src = `{"chapters":[{"title":"Section 1..3","label":"Range notes"},{"title":"Section 4","label":"Single notes"},{"title":"Part \"A..B\"","label":"Quoted title"}]}`
	ctx := context.Background()
	for _, tc := range []struct{ name, rule, want string }{
		{"field_range_label", `$.chapters.#(title=="Section 1..3").label`, "Range notes"},
		{"field_escaped_quote", `$.chapters.#(title=="Part \"A..B\"").label`, "Quoted title"},
		{"field_plain_control", `$.chapters.#(title=="Section 4").label`, "Single notes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(nil).EvalList(ctx, tc.rule, src)
			if err != nil || !reflect.DeepEqual(got, []string{tc.want}) {
				t.Fatalf("JSON filter result=%q err=%v want %q", got, err, tc.want)
			}
		})
	}
	t.Run("catalog_range_filter", func(t *testing.T) {
		e := New(nil)
		ns, err := e.EvalListNodes(ctx, `$.chapters.#(title=="Section 1..3")#`, src)
		if err != nil || len(ns) != 1 {
			t.Fatalf("JSON catalog selection count=%d err=%v, want one", len(ns), err)
		}
		got, err := e.EvalField(ctx, ns[0], "$.label")
		if err != nil || got != "Range notes" {
			t.Fatalf("catalog label=%q err=%v", got, err)
		}
	})
	t.Run("actual_recursive_descent_remains_unsupported", func(t *testing.T) {
		e := New(nil)
		rule := `$..chapters.#(title=="Section 1..3")#`
		if _, err := e.EvalList(ctx, rule, src); !errors.Is(err, sandbox.ErrUnsupportedRule) {
			t.Fatalf("scalar rule recursive descent error=%v", err)
		}
		if _, err := e.EvalListNodes(ctx, rule, src); !errors.Is(err, sandbox.ErrUnsupportedRule) {
			t.Fatalf("list rule recursive descent error=%v", err)
		}
	})
}
