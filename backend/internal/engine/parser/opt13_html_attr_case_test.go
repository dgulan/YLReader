package parser

import (
	"context"
	"slices"
	"testing"
)

func TestOPT13HTMLAttributeGettersKeepAuthoredLetterCase(t *testing.T) {
	ctx := context.Background()
	e := New(nil)
	const page = `<article><a href="/ch-1" data-chapter="first">第一章</a><a href="/ch-2" data-chapter="second">第二章</a></article><svg viewBox="0 0 12 12"></svg>`
	t.Run("uppercase_multi_link_getter", func(t *testing.T) {
		got, err := e.EvalList(ctx, "a@HREF", page)
		want := []string{"/ch-1", "/ch-2"}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("OPT13_HTML_ATTR_CASE got=%q want=%q err=%v", got, want, err)
		}
	})
	t.Run("mixed_case_relative_field", func(t *testing.T) {
		list, err := e.EvalListNodes(ctx, "article", page)
		if err != nil || len(list) != 1 {
			t.Fatalf("article list %v %v", list, err)
		}
		got, err := e.EvalField(ctx, list[0], "a@Data-ChApTeR")
		if got != "first" || err != nil {
			t.Fatalf("OPT13_HTML_ATTR_CASE got=%q want first err=%v", got, err)
		}
	})
	t.Run("lowercase_and_svg_exact_keep_legacy_results", func(t *testing.T) {
		for _, v := range []struct {
			rule string
			want []string
		}{{"a@href", []string{"/ch-1", "/ch-2"}}, {"svg@viewBox", []string{"0 0 12 12"}}, {"svg@VIEWBOX", nil}} {
			got, err := e.EvalList(ctx, v.rule, page)
			if err != nil || !slices.Equal(got, v.want) {
				t.Errorf("%s got=%q want=%q err=%v", v.rule, got, v.want, err)
			}
		}
	})
}
