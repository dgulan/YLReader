package parser

import (
	"context"
	"testing"
)

func TestOPT07CSSColonIDShorthand(t *testing.T) {
	const body = `<main><section id="reader:content"><p>River bank</p></section><section id="toc:chapters"><a href="/first">First</a><a href="/second">Second</a></section><section id="plain"><p>Ordinary</p></section><aside><div id="legacy"><p>Keep original</p></div></aside><div id="legacy:first-child"><p>Do not take the fallback</p></div></main>`
	for _, tc := range []struct{ name, rule, want string }{
		{"chapter_body", "id.reader:content@p@text", "River bank"},
		{"catalog_link", "id.toc:chapters@a.1@href", "/second"},
		{"plain_id", "id.plain@p@text", "Ordinary"},
		{"explicit_css", `#reader\:content@p@text`, "River bank"},
		{"keeps_existing_selector", "id.legacy:first-child@p@text", "Keep original"},
		{"real_missing", "id.reader:missing@p@text", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(nil).Eval(context.Background(), tc.rule, body)
			if err != nil || got != tc.want {
				t.Fatalf("ID shorthand result = %q, err=%v; want %q", got, err, tc.want)
			}
		})
	}
}
