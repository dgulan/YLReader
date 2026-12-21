package parser

import (
	"slices"
	"testing"
)

func TestOPT03CSSKnownTextTagsDoNotSelectClasses(t *testing.T) {
	const markup = `<div class="time">unrelated time card</div><div class="mark">unrelated mark card</div><div class="summary">unrelated summary card</div><div class="book_name">Chapter title</div><p class="default">Fallback title</p>`
	p := New(nil)
	for _, tc := range []struct {
		name, rule, doc string
		want            []string
	}{
		{"time is not a class", "time@text", markup, nil},
		{"mark is not a class", "mark@text", markup, nil},
		{"summary is not a class", "summary@text", markup, nil},
		{"explicit alternative", "summary@text || .default@text", markup, []string{"Fallback title"}},
		{"actual time element", "time@text", markup + `<time datetime="2026-01-01">January</time>`, []string{"January"}},
		{"explicit class", ".summary@text", markup, []string{"unrelated summary card"}},
		{"legacy bare class", "book_name@text", markup, []string{"Chapter title"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, err := p.EvalList(t.Context(), tc.rule, tc.doc)
			if err != nil || !slices.Equal(results, tc.want) {
				t.Fatalf("selector %q confused element and class: got %q, want %q, err %v", tc.rule, results, tc.want, err)
			}
		})
	}
}
