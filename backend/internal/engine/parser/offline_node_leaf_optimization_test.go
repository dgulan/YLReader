package parser

import (
	"golang.org/x/net/html"
	"testing"
)

func TestOfflineNodeTextSingleLeaf(t *testing.T) {
	base := func(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: s} }
	root := &html.Node{Type: html.ElementNode, Data: "div"}
	root.AppendChild(base("  山海经  "))
	text := base("  章节  ")
	comments := &html.Node{Type: html.ElementNode}
	comments.AppendChild(&html.Node{Type: html.CommentNode, Data: "忽略"})
	comments.AppendChild(base(" 正文 "))
	nested := &html.Node{Type: html.ElementNode}
	child := &html.Node{Type: html.ElementNode}
	child.AppendChild(base("甲"))
	nested.AppendChild(child)
	nested.AppendChild(base("乙"))
	for _, tc := range []struct {
		n    RuleNode
		want string
	}{
		{RuleNode{Kind: NodeHTML, docNode: root}, "山海经"}, {RuleNode{Kind: NodeHTML, docNode: text}, "章节"},
		{RuleNode{Kind: NodeHTML, docNode: comments}, "正文"}, {RuleNode{Kind: NodeHTML, docNode: nested}, "甲乙"},
		{RuleNode{Kind: NodeHTML}, ""}, {RuleNode{Kind: NodeHTML, docNode: &html.Node{Type: html.CommentNode, Data: "忽略"}}, ""},
		{RuleNode{Kind: NodeJSON, raw: []byte(` {"name":"正文"} `)}, ` {"name":"正文"} `},
		{RuleNode{Kind: NodeText, text: "  保留  "}, "  保留  "},
	} {
		if got := tc.n.Text(); got != tc.want {
			t.Errorf("Text got %q, want %q", got, tc.want)
		}
	}
	if t.Failed() {
		return
	}
	n := RuleNode{Kind: NodeHTML, docNode: root}
	var got string
	a := testing.AllocsPerRun(100, func() { got = n.Text() })
	t.Logf("NODE_LEAF allocs/op=%.2f", a)
	if got != "山海经" || a != 0 {
		t.Errorf("NODE_LEAF_BUDGET allocs/op=%.2f want 0; result %q", a, got)
	}
}
