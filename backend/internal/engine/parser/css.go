package parser

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"

	"yreader/backend/internal/engine/sandbox"
)

// evalCSS 用 goquery 求值 CSS 规则（默认模式），支持 && / || / %% 组合与
// selector@getter 提取（getter：text/textNodes/ownText/html/all/属性名）。
// 选择器支持 Legado 简写：class./tag./id./text./children 及单索引 .N / .-N / [N]。
func evalCSS(rule, content string) ([]string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	rule = strings.TrimSpace(rule)
	if rule == "" {
		text, err := boundedSelectionText(doc.Selection, maxParsedOutputBytes)
		if err != nil {
			return nil, err
		}
		return []string{text}, nil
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
		budget := remaining
		if op == "||" {
			budget = maxParsedOutputBytes
		}
		temp, err := cssSegment(doc.Selection, seg, budget)
		if err != nil {
			return nil, err
		}
		// A text alternative succeeds as a group. Do not drop blank
		// positions from a group that also has substantive text.
		if op == "||" {
			if cssTextGetter(seg) &&
				!slices.ContainsFunc(temp, func(value string) bool {
					return strings.TrimSpace(value) != ""
				}) {
				continue
			}
		}
		if len(temp) > 0 {
			if op != "||" {
				for _, item := range temp {
					if len(item) > remaining {
						return nil, sandbox.ErrSandboxOutputLimit
					}
					remaining -= len(item)
				}
			}
			results = append(results, temp)
			if op == "||" {
				break
			}
		}
	}
	return combine(results, op), nil
}

func cssTextGetter(segment string) bool {
	i := lastTopLevelAt(segment)
	if i < 0 {
		return true // default getter
	}
	switch strings.TrimSpace(segment[i+1:]) {
	case "text", "ownText", "textNodes":
		return true
	}
	return false
}

// ContentIsPlainText reports whether every CSS branch returns decoded DOM
// text. Dynamic selectors, mixed getters and markup-producing replacements
// keep the existing HTML cleanup path.
func ContentIsPlainText(rule string) bool {
	lower := asciiLower(rule)
	if strings.Contains(lower, "<js>") || strings.Contains(lower, "@js:") ||
		strings.Contains(lower, "{{") || strings.Contains(lower, "@get:") || strings.Contains(lower, "@put:") {
		return false
	}
	mode, expr := detectMode(strings.TrimSpace(rule))
	if mode != ModeDefault {
		return false
	}
	body, _, replacement, _ := splitReplace(expr)
	if body == "" || strings.Contains(replacement, "<") {
		return false
	}
	segments, _, err := splitRule(body, "&&", "||", "%%")
	if err != nil || len(segments) == 0 {
		return false
	}
	for _, seg := range segments {
		if !cssTextGetter(seg) {
			return false
		}
	}
	return true
}

// cssSegment 求值单个 CSS 段落：按 @ 链式选择器，末段为 getter。
// 无 @ 时按 Legado 语义默认取文本。
func cssSegment(root *goquery.Selection, seg string, maxBytes int) ([]string, error) {
	getterAt := lastTopLevelAt(seg)
	if getterAt < 0 {
		return getResultLastBounded(selectElements(root, strings.TrimSpace(seg)), "text", maxBytes)
	}
	sel := root
	for _, p := range splitSelectorChain(seg[:getterAt]) {
		sel = selectElements(sel, p)
	}
	return getResultLastBounded(sel, strings.TrimSpace(seg[getterAt+1:]), maxBytes)
}

var (
	trailingDotIndex     = regexp.MustCompile(`\.(-?\d+)$`)
	trailingBracketIndex = regexp.MustCompile(`\[([!+0-9:, \t-]+)\]$`)
	exclusionSuffix      = regexp.MustCompile(`!([+-]?\d+(?::[+-]?\d+)*)$`)
)

// selectElements preserves the legacy exclusion-before-index contract, and
// supports closed, optionally reversed Legado ranges and discrete exclusions.
func selectElements(root *goquery.Selection, selector string) *goquery.Selection {
	base := strings.TrimSpace(selector)
	if base == "" {
		return root
	}
	var excluded []int
	stripExclusion := func() bool {
		if m := exclusionSuffix.FindStringSubmatch(base); m != nil && cssSuffixTopLevel(base, len(base)-len(m[0])) {
			for _, token := range strings.Split(m[1], ":") {
				n, err := strconv.Atoi(token)
				if err != nil {
					return false
				}
				excluded = append(excluded, n)
			}
			base = base[:len(base)-len(m[0])]
		}
		return true
	}
	if !stripExclusion() {
		return root.Slice(0, 0)
	}
	base = stripCSSWildcardSelectors(base)
	var spec string
	if m := trailingDotIndex.FindStringSubmatch(base); m != nil && cssSuffixTopLevel(base, len(base)-len(m[0])) {
		spec = m[1]
		base = base[:len(base)-len(m[0])]
	} else if m := trailingBracketIndex.FindStringSubmatch(base); m != nil && cssSuffixTopLevel(base, len(base)-len(m[0])) {
		spec = m[1]
		base = base[:len(base)-len(m[0])]
	}
	if len(excluded) == 0 && !stripExclusion() {
		return root.Slice(0, 0)
	}
	base = strings.TrimSpace(base)
	var sel *goquery.Selection
	if base == "" {
		sel = root.Children()
	} else {
		sel = findBySelector(root, base)
	}
	if len(excluded) != 0 {
		omit := make(map[int]bool, len(excluded))
		for _, i := range excluded {
			if i < 0 {
				i += len(sel.Nodes)
			}
			if i >= 0 && i < len(sel.Nodes) {
				omit[i] = true
			}
		}
		filtered := sel.Slice(0, 0)
		filtered.Nodes = make([]*html.Node, 0, len(sel.Nodes)-len(omit))
		for i, node := range sel.Nodes {
			if !omit[i] {
				filtered.Nodes = append(filtered.Nodes, node)
			}
		}
		sel = filtered
	}
	if spec == "" {
		return sel
	}
	return cssSelectIndices(sel, spec)
}

// Only punctuation at top level can introduce an index suffix. Quoted
// attribute values, escaped literals and selectors nested in CSS functions
// keep their original spelling.
func cssSuffixTopLevel(s string, end int) bool {
	if cssEscapedAt(s, end) {
		return false
	}
	var quote byte
	brackets, parens := 0, 0
	for i := 0; i < end; i++ {
		c := s[i]
		if c == '\\' {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '[':
			brackets++
		case ']':
			brackets--
		case '(':
			if brackets == 0 {
				parens++
			}
		case ')':
			if brackets == 0 {
				parens--
			}
		}
	}
	return quote == 0 && brackets == 0 && parens == 0
}

// Closed ranges may walk either direction; clamp the intersection before
// iteration so even huge signed endpoints cannot cause unbounded work.
func cssSelectIndices(sel *goquery.Selection, spec string) *goquery.Selection {
	spec = strings.TrimSpace(spec)
	exclude := strings.HasPrefix(spec, "!")
	if exclude {
		spec = strings.TrimSpace(spec[1:])
	}
	n := len(sel.Nodes)
	picked := make(map[int]bool)
	var order []int
	add := func(i int) {
		if i >= 0 && i < n && !picked[i] {
			picked[i] = true
			order = append(order, i)
		}
	}
	parse := func(s string, otherwise int) (int, bool) {
		s = strings.TrimSpace(s)
		if s == "" {
			return otherwise, true
		}
		i, err := strconv.Atoi(s)
		if err != nil {
			return 0, false
		}
		if i < 0 {
			i += n
		}
		return i, true
	}
	for _, part := range strings.Split(spec, ",") {
		first, last, rangePart := strings.Cut(part, ":")
		if !rangePart {
			if strings.TrimSpace(first) == "" {
				return sel.Slice(0, 0)
			}
			i, ok := parse(first, 0)
			if !ok {
				return sel.Slice(0, 0)
			}
			add(i)
			continue
		}
		a, okA := parse(first, 0)
		b, okB := parse(last, n-1)
		if !okA || !okB {
			return sel.Slice(0, 0)
		}
		// Omitted endpoints and positive-to-negative endpoints describe
		// forward slices, not reversed ranges when the node list is short.
		rawStart, _ := strconv.Atoi(strings.TrimSpace(first))
		rawEnd, _ := strconv.Atoi(strings.TrimSpace(last))
		forwardOnly := strings.TrimSpace(first) == "" || strings.TrimSpace(last) == "" ||
			(rawStart >= 0 && rawEnd < 0)
		if a <= b {
			for i := max(a, 0); i <= min(b, n-1); i++ {
				add(i)
			}
		} else if !forwardOnly {
			for i := min(a, n-1); i >= max(b, 0); i-- {
				add(i)
			}
		}
	}
	out := sel.Slice(0, 0)
	if exclude {
		out.Nodes = make([]*html.Node, 0, n-len(picked))
		for i, node := range sel.Nodes {
			if !picked[i] {
				out.Nodes = append(out.Nodes, node)
			}
		}
	} else {
		out.Nodes = make([]*html.Node, 0, len(order))
		for _, i := range order {
			out.Nodes = append(out.Nodes, sel.Nodes[i])
		}
	}
	return out
}

// cssEscapedAt distinguishes literal CSS punctuation from Legado suffix markers.
func cssEscapedAt(selector string, index int) bool {
	backslashes := 0
	for i := index - 1; i >= 0 && selector[i] == '\\'; i-- {
		backslashes++
	}
	return backslashes%2 != 0
}

// stripCSSWildcardSelectors removes the Legado all-elements marker without
// rewriting CSS strings, attribute selectors or escaped literal brackets.
func stripCSSWildcardSelectors(s string) string {
	if !strings.Contains(s, "[*]") {
		return s
	}
	var out strings.Builder
	start, depth := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '[':
			if depth == 0 && strings.HasPrefix(s[i:], "[*]") {
				out.WriteString(s[start:i])
				i += 2
				start = i + 1
				continue
			}
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		}
	}
	if start == 0 {
		return s
	}
	out.WriteString(s[start:])
	return out.String()
}

// findBySelector 把 Legado 选择器简写转成标准 CSS 并查找后代。
// 对裸标识符（如 `book_name`，既非合法标签也无 class 前缀）回退为 class 选择器，
// 兼容线上大量以裸类名书写规则的 Legado 书源。
func findBySelector(root *goquery.Selection, sel string) *goquery.Selection {
	if sel == "children" {
		return root.Children()
	}
	if i := strings.IndexByte(sel, '.'); i > 0 {
		switch sel[:i] {
		case "class":
			// `class.a b` 在 Legado 中表示同一元素同时具备多个类。
			return root.Find("." + strings.Join(strings.Fields(sel[i+1:]), "."))
		case "tag":
			return root.Find(sel[i+1:])
		case "id":
			id := sel[i+1:]
			found := root.Find("#" + id)
			// A qualified element ID may contain literal colons. Retain
			// successful legacy selectors before trying the literal form.
			if found.Length() == 0 && qualifiedHTMLID.MatchString(id) {
				return root.Find("#" + strings.ReplaceAll(id, ":", `\:`))
			}
			if found.Length() == 0 && dottedHTMLID.MatchString(id) {
				return root.Find("#" + strings.ReplaceAll(id, ".", `\.`))
			}
			return found
		case "text":
			return root.Find(":contains(" + sel[i+1:] + ")")
		}
	}
	found := root.Find(sel)
	if found.Length() == 0 && bareIdent.MatchString(sel) && !htmlTags[strings.ToLower(sel)] {
		if alt := root.Find("." + sel); alt.Length() > 0 {
			return alt
		}
	}
	return found
}

var (
	bareIdent       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	dottedHTMLID    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)+$`)
	qualifiedHTMLID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(?::[A-Za-z0-9_-]+)+$`)
	htmlTags        = map[string]bool{
		"a": true, "abbr": true, "article": true, "aside": true, "b": true, "big": true,
		"blockquote": true, "body": true, "br": true, "button": true, "center": true,
		"code": true, "dd": true, "div": true, "dl": true, "dt": true, "em": true,
		"figure": true, "font": true, "footer": true, "form": true, "h1": true, "h2": true,
		"h3": true, "h4": true, "h5": true, "h6": true, "head": true, "header": true,
		"hr": true, "html": true, "i": true, "iframe": true, "img": true, "input": true,
		"label": true, "li": true, "main": true, "mark": true, "nav": true, "ol": true, "option": true,
		"p": true, "pre": true, "s": true, "section": true, "select": true, "small": true,
		"span": true, "strong": true, "sub": true, "summary": true, "sup": true, "table": true, "tbody": true,
		"td": true, "textarea": true, "tfoot": true, "th": true, "thead": true, "time": true, "title": true,
		"tr": true, "u": true, "ul": true,
	}
)

// getResultLast 按 getter 从选择集中提取文本（对齐 AnalyzeByJSoup.getResultLast）。
func getResultLast(sel *goquery.Selection, getter string) []string {
	out, _ := getResultLastBounded(sel, getter, -1)
	return out
}

type boundedStringWriter struct {
	b     strings.Builder
	limit int
}

func (w *boundedStringWriter) Write(p []byte) (int, error) {
	if w.limit >= 0 && len(p) > w.limit-w.b.Len() {
		return 0, sandbox.ErrSandboxOutputLimit
	}
	return w.b.Write(p)
}

func boundedSelectionText(sel *goquery.Selection, limit int) (string, error) {
	if sel == nil || len(sel.Nodes) == 0 {
		return "", nil
	}
	var b strings.Builder
	remaining := limit
	for _, node := range sel.Nodes {
		if err := appendBoundedNodeText(&b, node, &remaining); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func boundedNodeText(node *html.Node, limit int) (string, error) {
	if child := node.FirstChild; node.Type == html.ElementNode &&
		child != nil && child.Type == html.TextNode && child.NextSibling == nil && child.FirstChild == nil {
		if limit >= 0 && len(child.Data) > limit {
			return "", sandbox.ErrSandboxOutputLimit
		}
		return child.Data, nil
	}
	var b strings.Builder
	remaining := limit
	if err := appendBoundedNodeText(&b, node, &remaining); err != nil {
		return "", err
	}
	return b.String(), nil
}

func appendBoundedNodeText(b *strings.Builder, root *html.Node, remaining *int) error {
	if root == nil {
		return nil
	}
	if root.Type == html.TextNode {
		if *remaining >= 0 {
			if len(root.Data) > *remaining {
				return sandbox.ErrSandboxOutputLimit
			}
			*remaining -= len(root.Data)
		}
		b.WriteString(root.Data)
		return nil
	}
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if err := appendBoundedNodeText(b, child, remaining); err != nil {
			return err
		}
	}
	return nil
}

func boundedOuterHTML(node *html.Node, limit int) (string, error) {
	w := boundedStringWriter{limit: limit}
	if err := html.Render(&w, node); err != nil {
		return "", err
	}
	return w.b.String(), nil
}

func getResultLastBounded(sel *goquery.Selection, getter string, maxBytes int) ([]string, error) {
	remaining := maxBytes
	charge := func(n int) error {
		if remaining < 0 {
			return nil
		}
		if n > remaining {
			return sandbox.ErrSandboxOutputLimit
		}
		remaining -= n
		return nil
	}
	switch getter {
	case "text":
		var out []string
		for _, node := range sel.Nodes {
			text, err := boundedNodeText(node, remaining)
			if err != nil {
				return nil, err
			}
			if text != "" {
				if err := charge(len(text)); err != nil {
					return nil, err
				}
				out = append(out, text)
			}
		}
		return out, nil
	case "textNodes":
		var out []string
		for _, parent := range sel.Nodes {
			var first string
			var b strings.Builder
			for child := parent.FirstChild; child != nil; child = child.NextSibling {
				if child.Type != html.TextNode {
					continue
				}
				text := strings.TrimSpace(child.Data)
				if text == "" {
					continue
				}
				if first == "" {
					if remaining >= 0 && len(text) > remaining {
						return nil, sandbox.ErrSandboxOutputLimit
					}
					first = text
					continue
				}
				if b.Len() == 0 {
					b.WriteString(first)
				}
				if remaining >= 0 && b.Len()+1+len(text) > remaining {
					return nil, sandbox.ErrSandboxOutputLimit
				}
				b.WriteByte('\n')
				b.WriteString(text)
			}
			if b.Len() > 0 {
				s := b.String()
				if err := charge(len(s)); err != nil {
					return nil, err
				}
				out = append(out, s)
			} else if first != "" {
				if err := charge(len(first)); err != nil {
					return nil, err
				}
				out = append(out, first)
			}
		}
		return out, nil
	case "ownText":
		var out []string
		for _, parent := range sel.Nodes {
			text, err := boundedOwnText(parent, remaining)
			if err != nil {
				return nil, err
			}
			if text != "" {
				if err := charge(len(text)); err != nil {
					return nil, err
				}
				out = append(out, text)
			}
		}
		return out, nil
	case "html":
		sel = sel.Clone()
		sel.Find("script, style").Remove()
		var out []string
		for _, node := range sel.Nodes {
			h, err := boundedOuterHTML(node, remaining)
			if err != nil {
				if err == sandbox.ErrSandboxOutputLimit {
					return nil, err
				}
				continue
			}
			if h != "" {
				if err := charge(len(h)); err != nil {
					return nil, err
				}
				out = append(out, h)
			}
		}
		return out, nil
	case "all":
		var out []string
		for _, node := range sel.Nodes {
			h, err := boundedOuterHTML(node, remaining)
			if err != nil {
				if err == sandbox.ErrSandboxOutputLimit {
					return nil, err
				}
				continue
			}
			if h != "" {
				if err := charge(len(h)); err != nil {
					return nil, err
				}
				out = append(out, h)
			}
		}
		return out, nil
	default:
		var out []string
		seen := map[string]bool{}
		for i := range sel.Nodes {
			s := &goquery.Selection{Nodes: sel.Nodes[i : i+1]}
			if v, ok := cssHTMLAttribute(s, getter); ok && v != "" && !seen[v] {
				if err := charge(len(v)); err != nil {
					return nil, err
				}
				seen[v] = true
				out = append(out, v)
			}
		}
		return out, nil
	}
}

func boundedOwnText(parent *html.Node, limit int) (string, error) {
	var b strings.Builder
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			if limit >= 0 && len(child.Data) > limit-b.Len() {
				return "", sandbox.ErrSandboxOutputLimit
			}
			b.WriteString(child.Data)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// CSS field getters honor the same HTML case rules as direct node attributes.
func cssHTMLAttribute(s *goquery.Selection, key string) (string, bool) {
	if v, ok := s.Attr(key); ok {
		return v, true
	}
	node := s.Get(0)
	if node.Namespace != "" || node.Type != html.ElementNode {
		return "", false
	}
	var hasUpper bool
	for i := 0; i < len(key); i++ {
		if key[i] > 127 {
			return "", false
		}
		if key[i] >= 'A' && key[i] <= 'Z' {
			hasUpper = true
		}
	}
	if !hasUpper {
		return "", false
	}
	lower := strings.ToLower(key)
	for _, attr := range node.Attr {
		if attr.Namespace == "" && attr.Key == lower {
			return attr.Val, true
		}
	}
	return "", false
}

// ownText 返回元素的直接文本节点内容。
func ownText(parent *html.Node) string {
	var b strings.Builder
	for child := parent.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			b.WriteString(child.Data)
		}
	}
	return strings.TrimSpace(b.String())
}

// combine 按操作符合并多段结果：|| 首个非空（已 break）、%% 交错、&& 顺序追加。
func combine[T any](results [][]T, op string) []T {
	if len(results) == 0 {
		return []T{}
	}
	if op == "%%" {
		n := len(results[0])
		capHint := 0
		for _, r := range results {
			m := min(n, len(r))
			if m > int(^uint(0)>>1)-capHint {
				capHint = 0 // Keep append growth if total capacity cannot be expressed.
				break
			}
			capHint += m
		}
		out := make([]T, 0, capHint)
		for i := 0; i < n; i++ {
			for _, r := range results {
				if i < len(r) {
					out = append(out, r[i])
				}
			}
		}
		return out
	}
	// Sequential combination can allocate once, including for many segments.
	if out := slices.Concat(results...); out != nil {
		return out
	}
	return []T{}
}
