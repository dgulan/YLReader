package parser

import (
	"encoding/json"
	"strings"

	"github.com/antchfx/htmlquery"
	"golang.org/x/net/html"
)

// RuleNodeKind 是列表节点的载体类型。
type RuleNodeKind int

const (
	// NodeHTML 表示 HTML 节点（CSS / XPath 切分产出）。
	NodeHTML RuleNodeKind = iota
	// NodeJSON 表示 JSON 节点（JSON 数组切分产出）。
	NodeJSON
	// NodeText 表示纯文本节点（JS / 正则切分产出）。
	NodeText
)

// RuleNode 是列表切分产出的一条结构化节点。字段不导出，统一走访问器，
// 避免与 html 包名冲突（docNode 而非 html）。
type RuleNode struct {
	Kind    RuleNodeKind
	docNode *html.Node      // NodeHTML 时有效
	raw     json.RawMessage // NodeJSON 时有效
	text    string          // NodeText 时有效
}

// Text 返回节点纯文本（对齐 M1a 提取逻辑）。
func (n RuleNode) Text() string {
	switch n.Kind {
	case NodeHTML:
		if n.docNode == nil {
			return ""
		}
		// A single text leaf needs no intermediate copy from InnerText.
		if n.docNode.Type == html.TextNode {
			return strings.TrimSpace(n.docNode.Data)
		}
		if child := n.docNode.FirstChild; n.docNode.Type == html.ElementNode &&
			child != nil && child.Type == html.TextNode && child.NextSibling == nil {
			return strings.TrimSpace(child.Data)
		}
		return strings.TrimSpace(htmlquery.InnerText(n.docNode))
	case NodeJSON:
		return string(n.raw)
	default:
		return n.text
	}
}

// OuterHTML 返回序列化 HTML 串（供需要整段 HTML 兜底求值的场景）。
func (n RuleNode) OuterHTML() string {
	if n.Kind != NodeHTML || n.docNode == nil {
		return n.Text()
	}
	// Table fragments need context when parsed again. Render into the same
	// builder as the wrappers to avoid copying the serialized fragment.
	var prefix, suffix string
	switch strings.ToLower(n.docNode.Data) {
	case "thead", "tbody", "tfoot":
		prefix, suffix = "<table>", "</table>"
	case "tr":
		prefix, suffix = "<table><tbody>", "</tbody></table>"
	case "td", "th":
		prefix, suffix = "<table><tbody><tr>", "</tr></tbody></table>"
	}
	var b strings.Builder
	b.WriteString(prefix)
	if err := html.Render(&b, n.docNode); err != nil {
		return ""
	}
	b.WriteString(suffix)
	return b.String()
}

// Attr 提取属性值；属性名大小写不敏感（脏 HTML 中 HREF/Href/href 混用）。
func (n RuleNode) Attr(key string) string {
	if n.Kind != NodeHTML || n.docNode == nil {
		return ""
	}
	for _, a := range n.docNode.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// Raw 返回底层字节串表征（HTML→OuterHTML，JSON→原始片段，文本→原串）。
func (n RuleNode) Raw() string {
	switch n.Kind {
	case NodeHTML:
		return n.OuterHTML()
	case NodeJSON:
		return string(n.raw)
	default:
		return n.text
	}
}
