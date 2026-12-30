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
		if len(content) > maxParsedOutputBytes {
			return nil, sandbox.ErrSandboxOutputLimit
		}
		return []string{content}, nil
	}
	segs, op, err := splitRule(rule, "&&", "||", "%%")
	if err != nil {
		return nil, err
	}
	var results [][]string
	remaining := maxParsedOutputBytes
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		nodes, err := htmlquery.QueryAll(doc, seg)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid xpath %q: %v", sandbox.ErrRuleExecution, seg, err)
		}
		budget := remaining
		if op == "||" {
			budget = maxParsedOutputBytes
		}
		temp := make([]string, 0, len(nodes))
		used := 0
		for _, n := range nodes {
			// Indentation alone cannot make an alternative succeed. Preserve
			// the original spacing of values returned to the caller.
			s, err := boundedXPathValueText(n, budget-used)
			if err != nil {
				return nil, err
			}
			if s != "" && (op != "||" || strings.TrimSpace(s) != "") {
				used += len(s)
				temp = append(temp, s)
			}
		}
		if len(temp) > 0 {
			if op != "||" {
				remaining -= used
			}
			results = append(results, temp)
			if op == "||" {
				break
			}
		}
	}
	return combine(results, op), nil
}

// boundedXPathValueText mirrors htmlquery.InnerText's exact text-node traversal
// while rejecting subtrees whose accumulated output exceeds maxBytes before
// allocating unbounded strings.
func boundedXPathValueText(n *html.Node, maxBytes int) (string, error) {
	if maxBytes < 0 {
		return "", sandbox.ErrSandboxOutputLimit
	}
	if n.Type == html.TextNode {
		if len(n.Data) > maxBytes {
			return "", sandbox.ErrSandboxOutputLimit
		}
		return n.Data, nil
	}
	if child := n.FirstChild; n.Type == html.ElementNode &&
		child != nil && child.Type == html.TextNode && child.NextSibling == nil {
		if len(child.Data) > maxBytes {
			return "", sandbox.ErrSandboxOutputLimit
		}
		return child.Data, nil
	}
	var b strings.Builder
	var walk func(*html.Node) error
	walk = func(cur *html.Node) error {
		if cur.Type == html.TextNode {
			if len(cur.Data) > maxBytes-b.Len() {
				return sandbox.ErrSandboxOutputLimit
			}
			b.WriteString(cur.Data)
			return nil
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(n); err != nil {
		return "", err
	}
	return b.String(), nil
}
