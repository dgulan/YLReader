package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestOPT07CSSEscapedNumericSuffix(t *testing.T) {
	const body = `<section id="chapter.2"><p>River scene</p></section><section class="toc!1"><a href="/first">First</a><a href="/second">Second</a></section><p class="item">Alpha</p><p class="item">Beta</p>`
	ctx := context.Background()
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"literal_dot", `#chapter\.2@text`, []string{"River scene"}},
		{"literal_bang", `.toc\!1@text`, []string{"FirstSecond"}},
		{"index_after_literal", `#chapter\.2.0@text`, []string{"River scene"}},
		{"real_index", ".item.1@text", []string{"Beta"}},
		{"real_exclusion", ".item!1@text", []string{"Alpha"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(nil).EvalList(ctx, tc.rule, body)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("result=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("catalog", func(t *testing.T) {
		e := New(nil)
		nodes, err := e.EvalListNodes(ctx, `.toc\!1@a`, body)
		if err != nil || len(nodes) != 2 {
			t.Fatalf("catalog size=%d err=%v, want 2", len(nodes), err)
		}
		for i, want := range []string{"/first", "/second"} {
			got := nodes[i].Attr("href")
			if got != want {
				t.Fatalf("chapter %d URL=%q want=%q", i, got, want)
			}
		}
	})
}
