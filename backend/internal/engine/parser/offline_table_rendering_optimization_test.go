package parser

import (
	"golang.org/x/net/html"
	"strings"
	"testing"
)

func TestOfflineTableNodeRendering(t *testing.T) {
	v := func(tag string) *html.Node {
		root := &html.Node{Type: html.ElementNode, Data: tag}
		root.AppendChild(&html.Node{Type: html.TextNode, Data: strings.Repeat("书&", 64)})
		return root
	}
	ref := func(n *html.Node) string {
		var b strings.Builder
		if err := html.Render(&b, n); err != nil {
			return ""
		}
		out := b.String()
		switch strings.ToLower(n.Data) {
		case "tr":
			return "<table><tbody>" + out + "</tbody></table>"
		case "td", "th":
			return "<table><tbody><tr>" + out + "</tr></tbody></table>"
		}
		return out
	}
	for _, tag := range []string{"tr", "td", "th", "TR", "Td", "p", "div", "img"} {
		N := v(tag)
		n := RuleNode{Kind: NodeHTML, docNode: N}
		if g, w := n.OuterHTML(), ref(N); g != w {
			t.Errorf("tag %q: got %q want %q", tag, g, w)
		}
	}
	if t.Failed() {
		return
	}
	N := v("td")
	n := RuleNode{Kind: NodeHTML, docNode: N}
	var got, want string
	a := testing.AllocsPerRun(100, func() { got = n.OuterHTML() })
	old := testing.AllocsPerRun(100, func() { want = ref(N) })
	t.Logf("TABLE_NODE allocs/op=%.2f baseline_reference=%.2f", a, old)
	if got != want || a > old-1 {
		t.Errorf("TABLE_NODE_BUDGET allocs/op=%.2f want <=%.2f; same=%t", a, old-1, got == want)
	}
}
