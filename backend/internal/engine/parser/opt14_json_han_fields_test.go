package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestOPT14JSONHanQuotedBookFields(t *testing.T) {
	const doc = `{"书名":"星河","显示.书名":"宋本","显示":{"书名":"对照"},"books":[{"章.标题":"风起","name":"别名甲"},{"章.标题":"归舟","name":"别名乙"}],"书目":[{"标题":"春水"},{"标题":"暮雪"}]}`
	engine := New(nil)
	for _, c := range []struct {
		name, rule string
		want       []string
	}{
		{"quoted_han_root", "$[\"书名\"]", []string{"星河"}},
		{"quoted_han_with_dots", "$[\"显示.书名\"]", []string{"宋本"}},
		{"quoted_han_projection", "$.books[*][\"章.标题\"]", []string{"风起", "归舟"}},
		{"nested_han_control", "$.显示.书名", []string{"对照"}},
		{"ascii_quoted_control", "$.books[1][\"name\"]", []string{"别名乙"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := engine.EvalList(context.Background(), c.rule, doc)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("OPT14_HAN_JSON_FIELD: got=%q want=%q err=%v", got, c.want, err)
			}
		})
	}
	t.Run("quoted_han_book_list", func(t *testing.T) {
		ctx := context.Background()
		nodes, err := engine.EvalListNodes(ctx, "$[\"书目\"][*]", doc)
		if err != nil || len(nodes) != 2 {
			t.Fatalf("OPT14_HAN_JSON_FIELD: book list len=%d err=%v", len(nodes), err)
		}
		for i, want := range []string{"春水", "暮雪"} {
			got, err := engine.EvalField(ctx, nodes[i], "$.标题")
			if err != nil || got != want {
				t.Fatalf("book[%d] title=%q want=%q err=%v", i, got, want, err)
			}
		}
	})
}
