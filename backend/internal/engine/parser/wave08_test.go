package parser

import (
	"context"
	"errors"
	"testing"

	"yreader/backend/internal/engine/sandbox"
)

func TestWave08NextURLCounterevidence(t *testing.T) {
	const body = `<a class="next" href="">first</a><a class="next" href="/two">next</a>`
	e := newTestEngine()
	for _, tc := range []struct{ name, rule, input, want string }{
		{"empty", "", body, ""},
		{"whitespace", " \t\n ", body, ""},
		{"no_match", ".none@href", body, ""},
		{"css_first_nonempty", ".next@href", body, "/two"},
		{"xpath_first_nonempty", "//a/@href", body, "/two"},
		{"json_first_nonempty", "$.next", `{"next":["","/two","/three"]}`, "/two"},
		{"json_numeric", "$.next", `{"next":2}`, "2"},
		{"css_chain", "body@a.next@href", body, "/two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalNextURL(t.Context(), tc.rule, tc.input)
			if err != nil || got != tc.want {
				t.Fatalf("next=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	if _, err := e.EvalNextURL(t.Context(), "$..next", `{"next":"/two"}`); !errors.Is(err, sandbox.ErrUnsupportedRule) {
		t.Errorf("recursive descent error=%v", err)
	}
	if _, err := e.EvalNextURL(t.Context(), ":[z-a]", body); !errors.Is(err, ErrRuleSyntax) {
		t.Errorf("regex syntax error=%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.EvalNextURL(ctx, ".next@href", body); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled error=%v", err)
	}
}
