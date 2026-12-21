package parser

import (
	"fmt"
	"strings"

	"github.com/antchfx/htmlquery"
	"golang.org/x/net/html"

	"yreader/backend/internal/engine/sandbox"
)

// evalXPath 用 htmlquery 求值 XPath 规则（@XPath: 或 `/` 前缀），支持
// && / || / %% 组合。InnerText 同时覆盖元素文本、text() 文本节点与
// @attr 属性节点（htmlquery 会把属性节点包装成带文本子节点的元素）。
func evalXPath(rule, content string) ([]string, error) {
	doc, err := htmlquery.Parse(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return []string{content}, nil
	}
	segs, op, err := splitRule(rule, "&&", "||", "%%")
	if err != nil {
		return nil, err
	}
	var results [][]string
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		nodes, err := htmlquery.QueryAll(doc, seg)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid xpath %q: %v", sandbox.ErrRuleExecution, seg, err)
		}
		temp := make([]string, 0, len(nodes))
		for _, n := range nodes {
			// Indentation alone cannot make an alternative succeed. Preserve
			// the original spacing of values returned to the caller.
			if s := xpathValueText(n); s != "" && (op != "||" || strings.TrimSpace(s) != "") {
				temp = append(temp, s)
			}
		}
		if len(temp) > 0 {
			results = append(results, temp)
			if op == "||" {
				break
			}
		}
	}
	return combine(results, op), nil
}

// xpathValueText keeps InnerText's exact spacing and falls back for mixed subtrees.
func xpathValueText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if child := n.FirstChild; n.Type == html.ElementNode &&
		child != nil && child.Type == html.TextNode && child.NextSibling == nil {
		return child.Data
	}
	return htmlquery.InnerText(n)
}
