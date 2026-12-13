package parser

import (
	"context"
	"testing"
)

func TestOPT13LiteralDotIDKeepsExistingSelectorPriority(t *testing.T) {
	for _, c := range []struct{ name, body, rule, want string }{
		{"literal_dot_heading", `<h2 id="part.intro">序章</h2>`, "id.part.intro@text", "序章"},
		{"literal_dot_catalog_link", `<a id="vol.active.chapter" href="/chapter/2">第二章</a>`, "id.vol.active.chapter@href", "/chapter/2"},
		{"matching_legacy_selector_control", `<div id="part.intro">不要选</div><div id="part" class="intro">既有选择</div>`, "id.part.intro@text", "既有选择"},
		{"plain_id_control", `<h2 id="part">第一章</h2>`, "id.part@text", "第一章"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := New(nil).EvalList(context.Background(), c.rule, c.body)
			if err != nil || len(got) != 1 || got[0] != c.want {
				t.Fatalf("OPT13_LITERAL_DOT: got %q want %q err %v", got, c.want, err)
			}
		})
	}
}
