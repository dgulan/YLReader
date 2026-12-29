package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/htmlquery"
	"github.com/tidwall/gjson"
	"golang.org/x/net/html"

	"yreader/backend/internal/engine/sandbox"
)

// ResetVars 清空当前引擎的局部变量（@put/@get 变量池）。
// 作用域契约：必须在每个 item 循环开始时调用一次，同一 item 内各字段共享，
// 严禁在单个字段求值前后调用。
func (e *Engine) ResetVars() {
	e.vars = map[string]any{}
}

// EvalListNodes 按单条列表规则切分内容，产出结构化节点列表。
// 直接复用 detectMode 做模式识别（支持 @@、/、@XPath:、@Json:、$.、$[、: regex）。
// 若规则含前置 JS 段落（<js>...</js> / @js:），先执行 JS 变换内容，再对最后
// 一段做列表切分。
func (e *Engine) EvalListNodes(ctx context.Context, listRule, content string) ([]RuleNode, error) {
	listRule = strings.TrimSpace(listRule)
	if listRule == "" {
		return []RuleNode{}, nil
	}

	segs := splitSourceRule(listRule)
	if len(segs) == 0 {
		return []RuleNode{}, nil
	}
	// 前置段落作为内容变换依次执行。
	for i := 0; i < len(segs)-1; i++ {
		out, err := e.evalSegmentAsContent(ctx, segs[i], content)
		if err != nil {
			return nil, err
		}
		content = out
	}

	last := segs[len(segs)-1]
	if last.mode == ModeJS {
		v, err := e.evalJSValue(ctx, last.raw, content)
		if err != nil {
			return nil, err
		}
		return nodesFromJSValue(v)
	}

	mode, rule := detectMode(last.raw)
	switch mode {
	case ModeXPath:
		return evalListNodesXPath(rule, content)
	case ModeJSON:
		return evalListNodesJSON(rule, content)
	case ModeRegex:
		return evalListNodesRegex(rule, content)
	case ModeJS:
		v, err := e.evalJSValue(ctx, rule, content)
		if err != nil {
			return nil, err
		}
		return nodesFromJSValue(v)
	default:
		return evalListNodesCSS(rule, content)
	}
}

// evalSegmentAsContent 把一个前置段落当作内容变换执行。
func (e *Engine) evalSegmentAsContent(ctx context.Context, seg sourceRule, content string) (string, error) {
	if seg.mode == ModeJS {
		return e.evalJSBody(ctx, seg.raw, content)
	}
	return e.Eval(ctx, seg.raw, content)
}

// evalJSBody 直接执行一段 JS（raw 为脚本体，无 <js> 包裹）。
func (e *Engine) evalJSBody(ctx context.Context, script, content string) (string, error) {
	if e.sb == nil {
		return "", sandbox.ErrRuleExecution
	}
	program, vars, err := e.bindJSDataSlots(ctx, script, content, content)
	if err != nil {
		return "", err
	}
	return e.sb.Eval(ctx, program, vars)
}

// evalJSValue 执行 JS 并返回导出后的 Go 值（用于数组/对象切分）。
func (e *Engine) evalJSValue(ctx context.Context, script, content string) (any, error) {
	if e.sb == nil {
		return nil, sandbox.ErrRuleExecution
	}
	program, vars, err := e.bindJSDataSlots(ctx, script, content, content)
	if err != nil {
		return nil, err
	}
	return e.sb.EvalValue(ctx, program, vars)
}

// nodesFromJSValue 把 JS 导出值包装为节点列表：数组逐项，对象→NodeJSON，
// 标量→NodeText，null/undefined→空列表。
func nodesFromJSValue(v any) ([]RuleNode, error) {
	switch vv := v.(type) {
	case nil:
		return []RuleNode{}, nil
	case []any:
		out := make([]RuleNode, 0, len(vv))
		for _, item := range vv {
			n, err := nodeFromJSElement(item)
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
		return out, nil
	default:
		n, err := nodeFromJSElement(vv)
		if err != nil {
			return nil, err
		}
		return []RuleNode{n}, nil
	}
}

func nodeFromJSElement(v any) (RuleNode, error) {
	switch vv := v.(type) {
	case map[string]any, []any:
		raw, err := json.Marshal(vv)
		if err != nil {
			return RuleNode{}, err
		}
		return RuleNode{Kind: NodeJSON, raw: raw}, nil
	case nil:
		return RuleNode{Kind: NodeText, text: ""}, nil
	case string:
		return RuleNode{Kind: NodeText, text: vv}, nil
	default:
		return RuleNode{Kind: NodeText, text: fmt.Sprint(vv)}, nil
	}
}

// evalListNodesCSS 用 goquery 按选择器链切分列表，支持 && / || / %% 组合。
func evalListNodesCSS(rule, content string) ([]RuleNode, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	segs, op, err := splitRule(strings.TrimSpace(rule), "&&", "||", "%%")
	if err != nil {
		return nil, err
	}
	var results [][]RuleNode
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		sel := doc.Selection
		for _, part := range splitSelectorChain(seg) {
			sel = selectElements(sel, part)
		}
		group := make([]RuleNode, 0, len(sel.Nodes))
		for _, n := range sel.Nodes {
			if n != nil {
				group = append(group, RuleNode{Kind: NodeHTML, docNode: n})
			}
		}
		if len(group) != 0 {
			results = append(results, group)
			if op == "||" {
				break
			}
		}
	}
	// Each goquery Selection is already unique. Keep deduplication for
	// overlaps only when results from several selections are combined.
	if len(results) == 1 {
		return results[0], nil
	}
	combined := combine(results, op)
	out := combined[:0]
	seen := make(map[*html.Node]bool)
	for _, node := range combined {
		if !seen[node.docNode] {
			seen[node.docNode] = true
			out = append(out, node)
		}
	}
	return out, nil
}

// evalListNodesXPath 用 htmlquery 切分列表。
func evalListNodesXPath(rule, content string) ([]RuleNode, error) {
	doc, err := htmlquery.Parse(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	segs, op, err := splitRule(strings.TrimSpace(rule), "&&", "||", "%%")
	if err != nil {
		return nil, err
	}
	var results [][]RuleNode
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		nodes, err := htmlquery.QueryAll(doc, seg)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid xpath %q: %v", sandbox.ErrRuleExecution, seg, err)
		}
		if len(nodes) > 0 {
			group := make([]RuleNode, 0, len(nodes))
			for _, n := range nodes {
				group = append(group, RuleNode{Kind: NodeHTML, docNode: n})
			}
			results = append(results, group)
			if op == "||" {
				break
			}
		}
	}
	return combine(results, op), nil
}

// evalListNodesJSON 用 gjson 切分 JSON 数组。
func evalListNodesJSON(rule, content string) ([]RuleNode, error) {
	rule = strings.TrimSpace(rule)
	// 递归下降 `..` 显式拒绝（gjson 无等价语义，静默降级不可诊断）。
	if hasJSONRecursiveDescent(rule) {
		return nil, fmt.Errorf("%w: recursive descent '..' is not supported", sandbox.ErrUnsupportedRule)
	}
	segs, op, err := splitRule(rule, "&&", "||", "%%")
	if err != nil {
		return nil, err
	}
	var results [][]RuleNode
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		res := gjson.Get(content, toGJSONPath(seg))
		if !res.Exists() || res.Type == gjson.Null {
			continue
		}
		var group []RuleNode
		if res.IsArray() {
			items := res.Array()
			group = make([]RuleNode, 0, len(items))
			for _, item := range items {
				group = append(group, RuleNode{Kind: NodeJSON, raw: json.RawMessage(item.Raw)})
			}
		} else {
			group = append(group, RuleNode{Kind: NodeJSON, raw: json.RawMessage(res.Raw)})
		}
		if len(group) > 0 {
			results = append(results, group)
			if op == "||" {
				break
			}
		}
	}
	return combine(results, op), nil
}

// evalListNodesRegex 用正则切分列表，每个匹配结果包装为 NodeText。
func evalListNodesRegex(rule, content string) ([]RuleNode, error) {
	re, err := compileCachedRegexp(rule)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuleSyntax, err)
	}
	limit := regexMatchLimit(re)
	if re.NumSubexp() == 0 {
		matches := re.FindAllString(content, limit+1)
		if len(matches) > limit {
			return nil, sandbox.ErrSandboxOutputLimit
		}
		out := make([]RuleNode, len(matches))
		totalBytes := 0
		for i, match := range matches {
			if len(match) > maxParsedOutputBytes-totalBytes {
				return nil, sandbox.ErrSandboxOutputLimit
			}
			totalBytes += len(match)
			out[i] = RuleNode{Kind: NodeText, text: match}
		}
		return out, nil
	}
	matches := re.FindAllStringSubmatchIndex(content, limit+1)
	if len(matches) > limit {
		return nil, sandbox.ErrSandboxOutputLimit
	}
	out := make([]RuleNode, len(matches))
	totalBytes := 0
	for i, m := range matches {
		var value string
		if m[2] >= 0 {
			value = content[m[2]:m[3]]
			if len(value) > maxParsedOutputBytes-totalBytes {
				return nil, sandbox.ErrSandboxOutputLimit
			}
			totalBytes += len(value)
		}
		out[i] = RuleNode{Kind: NodeText, text: value}
	}
	return out, nil
}

// EvalField 在单个节点上求值字段规则。
// 复用 M1a 的 EvalList 全套管线（|| / && / %% / ## / makeUp / @put / @get）；
// 仅对 CSS 的显式 @getter 与 JSON 的纯 @js: 做必要的预处理。
func (e *Engine) EvalField(ctx context.Context, node RuleNode, rule string) (string, error) {
	value, err := e.evalField(ctx, node, rule, func(list []string) (string, error) {
		return firstNonEmpty(list), nil
	}, false)
	return strings.TrimSpace(value), err
}

// EvalContent keeps all matched paragraphs in document order.
func (e *Engine) EvalContent(ctx context.Context, node RuleNode, rule string) (string, error) {
	return e.evalField(ctx, node, rule, func(list []string) (string, error) {
		return joinContentBounded(list, maxParsedOutputBytes)
	}, node.Kind == NodeHTML)
}

func joinContent(list []string) string {
	out, err := joinContentBounded(list, int(^uint(0)>>1))
	if err != nil {
		panic("strings: Join output length overflow")
	}
	return out
}

func joinContentBounded(list []string, maxBytes int) (string, error) {
	// Avoid collecting a second slice just to trim and skip empty paragraphs.
	var first string
	var size, count int
	for _, paragraph := range list {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		sep := 0
		if count == 0 {
			first = paragraph
		} else {
			sep = 1
		}
		if len(paragraph) > maxBytes-sep || size > maxBytes-len(paragraph)-sep {
			return "", sandbox.ErrSandboxOutputLimit
		}
		size += len(paragraph) + sep
		count++
	}
	if count < 2 {
		return first, nil
	}
	var b strings.Builder
	b.Grow(size)
	for _, paragraph := range list {
		if paragraph = strings.TrimSpace(paragraph); paragraph != "" {
			if b.Len() != 0 {
				b.WriteByte('\n')
			}
			b.WriteString(paragraph)
		}
	}
	return b.String(), nil
}

func (e *Engine) evalField(ctx context.Context, node RuleNode, rule string, combine func([]string) (string, error), htmlContent bool) (string, error) {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		return "", nil
	}

	mode, _ := detectFieldMode(rule)
	lower := asciiLower(rule)
	inlineJS := strings.Contains(lower, "<js>") || strings.Contains(lower, "@js:")
	if mode != ModeJS {
		// 使用与标准管线一致的模板分类，避免 /novel/{{$.id}} 在
		// NodeJSON 上尚未回填就被当作跨类型 XPath 拒绝。
		classified := sourceRule{raw: rule}
		if inlineJS {
			if segments := splitSourceRule(rule); len(segments) > 0 {
				classified = segments[0]
			}
		}
		if err := e.initRule(&classified); err != nil {
			return "", err
		}
		mode = classified.mode
	}
	// （1）跨类型不兼容预检。
	switch node.Kind {
	case NodeHTML:
		if mode == ModeJSON {
			return "", sandbox.ErrUnsupportedRule
		}
	case NodeJSON:
		if mode == ModeXPath || hasCSSPrefix(rule) {
			return "", sandbox.ErrUnsupportedRule
		}
	case NodeText:
		if mode == ModeXPath || mode == ModeJSON || hasCSSPrefix(rule) {
			return "", sandbox.ErrUnsupportedRule
		}
	}

	// （2）NodeJSON 无前缀的简单路径规则自动补 $.。
	body, _, _, _ := splitReplace(rule)
	if node.Kind == NodeJSON && mode == ModeDefault && jsonPlainPath.MatchString(body) {
		rule = "$." + rule
		mode, _ = detectMode(rule)
	}

	// A NodeJSON field starting with JS receives the decoded node in its
	// first step. Keep the existing temporary @get binding scoped to the field.
	var initialJSResult *any
	if node.Kind == NodeJSON && mode == ModeJS {
		var val any
		if err := json.Unmarshal(node.raw, &val); err == nil {
			initialJSResult = &val
			prev, had := e.vars["result"]
			e.vars["result"] = val
			defer func() {
				if had {
					e.vars["result"] = prev
				} else {
					delete(e.vars, "result")
				}
			}()
		}
	}

	// （3）CSS 显式 @getter：提前提取并返回，避免 @href 被当作选择器。
	// 仅对「非 @ 前缀、非模板、非 @put/@get」的默认模式规则生效。
	if mode == ModeDefault && !inlineJS && !strings.HasPrefix(rule, "@") && !strings.Contains(rule, "{{") &&
		!strings.Contains(rule, "@put:") && !strings.Contains(rule, "@get:") &&
		!strings.Contains(rule, "||") && !strings.Contains(rule, "&&") && !strings.Contains(rule, "%%") {
		body, repl, replacement, first := splitReplace(rule)
		selector, getter := splitGetter(body)
		switch {
		case getter == "" && selector != "":
			// 无 getter → 默认取文本：补 @text 复用 M1a 的 evalCSS。
			list, err := e.EvalList(ctx, body+"@text", node.Raw())
			if err != nil {
				return "", err
			}
			val, err := combine(list)
			if err != nil {
				return "", err
			}
			if repl != "" {
				if out := applyReplace([]string{val}, repl, replacement, first); len(out) > 0 {
					val = out[0]
				}
			}
			return strings.TrimSpace(val), nil
		case getter != "" && getter != "text" && selector != "" && simpleAttrRe.MatchString(getter):
			val, err := extractGetter(node, selector, getter, htmlContent)
			if err != nil {
				return "", err
			}
			if repl != "" {
				if out := applyReplace([]string{val}, repl, replacement, first); len(out) > 0 {
					val = out[0]
				}
			}
			return strings.TrimSpace(val), nil
		}
	}

	// （4）标准管线。
	list, err := e.evalList(ctx, rule, node.Raw(), nil, htmlContent, initialJSResult)
	if err != nil {
		return "", err
	}
	return combine(list)
}

// jsonPlainPath 匹配可安全补 `$.` 前缀的简单路径规则。
var jsonPlainPath = regexp.MustCompile(`^[A-Za-z0-9_.\[\]-]+$`)

// simpleAttrRe 匹配「简单属性名」getter；带 : / ( 等复杂 getter（如 @js:）必须走标准管线。
var simpleAttrRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// extractGetter 在节点上按 selector 查找子节点并提取 getter 值。
func extractGetter(node RuleNode, selector, getter string, htmlContent bool) (string, error) {
	if node.Kind != NodeHTML || node.docNode == nil {
		return "", nil
	}
	if selector == "" {
		if v := node.Attr(getter); v != "" {
			return v, nil
		}
		return "", nil
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(node.OuterHTML()))
	if err != nil {
		return "", nil
	}
	sel := doc.Selection
	for _, part := range splitSelectorChain(selector) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		sel = selectElements(sel, part)
	}
	if sel.Length() == 0 {
		return "", nil
	}
	out, err := getResultLastBounded(sel, getter, maxParsedOutputBytes)
	if err != nil {
		return "", err
	}
	if htmlContent {
		return joinContentBounded(out, maxParsedOutputBytes)
	}
	return firstNonEmpty(out), nil
}

// firstNonEmpty 返回列表中首个非空串。
func firstNonEmpty(list []string) string {
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// detectFieldMode 在 detectMode 基础上补上 `@js:` / `<js>` 前缀识别
// （Legado 的 JS 规则由 splitSourceRule 切分，detectMode 本身不覆盖）。
func detectFieldMode(rule string) (Mode, string) {
	trimmed := strings.TrimSpace(rule)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "@js:") {
		return ModeJS, jsScriptBody(trimmed)
	}
	if strings.HasPrefix(lower, "<js>") {
		return ModeJS, jsScriptBody(trimmed)
	}
	return detectMode(trimmed)
}

// jsScriptBody 从 `@js:xxx` / `<js>xxx</js>` 中提取脚本体；其它形式原样返回。
func jsScriptBody(rule string) string {
	lower := strings.ToLower(rule)
	if strings.HasPrefix(lower, "@js:") {
		return strings.TrimSpace(rule[len("@js:"):])
	}
	if strings.HasPrefix(lower, "<js>") && strings.HasSuffix(lower, "</js>") {
		return strings.TrimSpace(rule[len("<js>") : len(rule)-len("</js>")])
	}
	return rule
}
