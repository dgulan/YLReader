package parser

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"
	"yreader/backend/internal/engine/replacebudget"

	"yreader/backend/internal/engine/sandbox"
)

// Mode 是规则的模式（求值方式）。
type Mode int

const (
	// ModeDefault 表示 CSS 选择器（默认）。
	ModeDefault Mode = iota
	// ModeXPath 表示 XPath。
	ModeXPath
	// ModeJSON 表示 JSONPath。
	ModeJSON
	// ModeRegex 表示正则。
	ModeRegex
	// ModeJS 表示 JS 规则。
	ModeJS
)

// Engine 是规则求值引擎。vars 保存 @put/@get 变量，跨 Eval 调用共享。
// 变量值保持 any 原样（JSON 反序列化得到的 float64 不截断为 int）。
type Engine struct {
	sb   *sandbox.Sandbox
	vars map[string]any
}

// New 构建规则引擎。sb 为 nil 时 JS 规则与 {{ }} 回落会返回 ErrRuleExecution。
func New(sb *sandbox.Sandbox) *Engine {
	return &Engine{sb: sb, vars: map[string]any{}}
}

// SetVariableAny 设置任意类型的 @put/@get 变量，保持值原样（不做类型转换）。
func (e *Engine) SetVariableAny(k string, v any) {
	e.vars[k] = v
}

// SetVariable 是 SetVariableAny 的字符串便捷入口。
func (e *Engine) SetVariable(k, v string) {
	e.SetVariableAny(k, v)
}

// GetVariable 读取变量并导出为字符串（用于 @get:{key} 的规则字符串回填）；
// 未命中返回空串。
func (e *Engine) GetVariable(k string) string {
	v, ok := e.vars[k]
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// sourceRule 是一条解析后的规则段落。
type putEntry struct{ key, rule string }

type sourceRule struct {
	raw          string // 原始段落（调试用）
	mode         Mode
	rule         string // 去除 @put 后的规则体（仍含 ##、{{}}、@get、$n）
	put          []putEntry
	literal      bool   // $n 回填触发的 Regex：结果已是字面量，不再做正则匹配
	traceMode    string // StepTrace.Mode 字符串（对齐 DebugStep.mode 枚举）
	fromTemplate bool   // literal 由 {{...}} 触发（traceMode 标为 template）
}

var (
	putPattern    = regexp.MustCompile(`(?i)@put:\{`)
	getPattern    = regexp.MustCompile(`(?i)@get:\{([^}]+?)\}`)
	tmplPattern   = regexp.MustCompile(`\{\{([\s\S]*?)\}\}`)
	dollarPattern = regexp.MustCompile(`\$\d{1,2}`)
	makeUpPattern = regexp.MustCompile(dollarPattern.String() + "|" + getPattern.String() + "|" + tmplPattern.String())
)

func joinLinesBounded(list []string, maxBytes int) (string, error) {
	if len(list) == 0 {
		return "", nil
	}
	size := 0
	for i, item := range list {
		sep := 0
		if i > 0 {
			sep = 1
		}
		if len(item) > maxBytes-sep || size > maxBytes-len(item)-sep {
			return "", sandbox.ErrSandboxOutputLimit
		}
		size += len(item) + sep
	}
	return strings.Join(list, "\n"), nil
}

// Eval 求值规则，返回字符串结果（列表用 "\n" 连接，对齐 Legado getString）。
func (e *Engine) Eval(ctx context.Context, rule, source string) (string, error) {
	list, err := e.EvalList(ctx, rule, source)
	if err != nil {
		return "", err
	}
	joined, err := joinLinesBounded(list, maxParsedOutputBytes)
	if err != nil {
		return "", err
	}
	return html.UnescapeString(joined), nil
}

// EvalWithTrace 同 Eval，但额外返回逐级 StepTrace。phase 为调试阶段
// （search/explore/book_info/toc/content）；maxPreviewBytes 为 OutputPreview
// 上限（0 取默认 512，最大 4096）。
func (e *Engine) EvalWithTrace(ctx context.Context, phase, rule, source string, maxPreviewBytes int) (string, []StepTrace, error) {
	list, steps, err := e.EvalListWithTrace(ctx, phase, rule, source, maxPreviewBytes)
	if err != nil {
		return "", steps, err
	}
	joined, err := joinLinesBounded(list, maxParsedOutputBytes)
	if err != nil {
		return "", steps, err
	}
	return html.UnescapeString(joined), steps, nil
}

// EvalList 求值规则，返回列表结果（对齐 Legado getStringList）。
func (e *Engine) EvalList(ctx context.Context, rule, source string) ([]string, error) {
	return e.evalList(ctx, rule, source, nil, false, nil)
}

// EvalListWithTrace 同 EvalList，但额外返回逐级 StepTrace。
func (e *Engine) EvalListWithTrace(ctx context.Context, phase, rule, source string, maxPreviewBytes int) ([]string, []StepTrace, error) {
	rec := newTraceRecorder(phase, maxPreviewBytes)
	list, err := e.evalList(ctx, rule, source, rec, false, nil)
	return list, rec.steps, err
}

// evalList 是 EvalList / EvalListWithTrace 的公共实现。rec 为 nil 时不追踪。
func (e *Engine) evalList(ctx context.Context, rule, source string, rec *traceRecorder, htmlContent bool, initialJSResult *any) ([]string, error) {
	rules := splitSourceRule(rule)
	if len(rules) == 0 {
		return []string{}, nil
	}
	for i := range rules {
		if err := e.initRule(&rules[i]); err != nil {
			return nil, err
		}
	}

	result := []string{source}
	for i := range rules {
		sr := &rules[i]
		putSource := source
		if len(result) > 0 {
			putSource = result[0]
		}
		for _, entry := range sr.put {
			values, err := e.evalList(ctx, entry.rule, putSource, rec, false, nil)
			if err != nil {
				return nil, err
			}
			e.SetVariable(entry.key, html.UnescapeString(strings.Join(values, "\n")))
		}
		input := ""
		if len(result) > 0 {
			input = result[0]
		}

		start := time.Now()
		body, repl, replacement, first := sr.rule, "", "", false
		if sr.mode != ModeJS {
			body, repl, replacement, first = splitReplace(sr.rule)
		}
		// JavaScript uses fixed author code and bound values, not rule makeup.
		if sr.mode != ModeJS {
			var err error
			body, err = e.makeUp(ctx, body, result)
			if err != nil {
				rec.record(sr.traceMode, sr.rule, input, start, nil, err)
				return nil, err
			}
		}
		var next []string
		var evalErr error
		if body != "" {
			if sr.mode == ModeRegex && sr.literal {
				next = []string{body}
			} else {
				modeInput := result
				// Only a JS step consuming HTML chapter paragraphs gets the joined text.
				if htmlContent && sr.mode == ModeJS && i > 0 && rules[i-1].mode == ModeDefault && len(result) > 1 {
					joined, joinErr := joinContentBounded(result, maxParsedOutputBytes)
					if joinErr != nil {
						evalErr = joinErr
					} else {
						modeInput = []string{joined}
					}
				}
				var nodeResult *any
				if i == 0 {
					nodeResult = initialJSResult
				}
				if evalErr == nil {
					next, evalErr = e.evalMode(ctx, sr.mode, body, modeInput, nodeResult, input)
				}
			}
		} else if sr.mode == ModeRegex && sr.literal {
			next = []string{""}
		} else {
			next = result
		}
		if evalErr == nil && repl != "" {
			next = applyReplace(next, repl, replacement, first)
		}
		rec.record(sr.traceMode, sr.rule, input, start, next, evalErr)
		if evalErr != nil {
			return nil, evalErr
		}
		result = next
	}
	return result, nil
}

// initRule 解析模式、@put 与 `$n` 引发的 Regex 模式。
func (e *Engine) initRule(sr *sourceRule) error {
	explicitCSS := false
	main := sr.raw
	sr.put = nil
	if sr.mode == ModeJS {
		// splitSourceRule 已把 <js>...</js> / @js:... 段落标记为 ModeJS，
		// 这里保留，避免 detectMode 把它们误判为 CSS。
		sr.rule = sr.raw
	} else {
		main = takeLeadingPuts(main, &sr.put)
		explicitCSS = hasCSSPrefix(main)
		sr.mode, sr.rule = detectMode(main)
	}
	if sr.mode != ModeJS {
		// Embedded puts use the same balanced assignment parser as leading
		// puts, preserving order even when a child value contains @get:{...}.
		var cleaned strings.Builder
		last := 0
		for _, loc := range putPattern.FindAllStringIndex(sr.rule, -1) {
			if loc[0] < last {
				continue
			}
			end, _ := putBlockEnd(sr.rule[loc[1]:])
			if end <= 0 {
				continue
			}
			end += loc[1] + 1
			takeLeadingPuts(sr.rule[loc[0]:end], &sr.put)
			cleaned.WriteString(sr.rule[last:loc[0]])
			last = end
		}
		if last > 0 {
			cleaned.WriteString(sr.rule[last:])
			sr.rule = cleaned.String()
		}
	}
	sr.rule = strings.TrimSpace(sr.rule)
	if sr.mode != ModeJS && sr.mode != ModeRegex {
		// Classify only the body. Replacement captures belong to RE2 and
		// cannot turn a selector into a literal value.
		body, _, _, _ := splitReplace(sr.rule)
		template := tmplPattern.FindStringIndex(body)
		variable := getPattern.FindStringIndex(body)
		expansion := template
		if variable != nil && (expansion == nil || variable[0] < expansion[0]) {
			expansion = variable
		}
		explicitSelector := explicitCSS || strings.HasPrefix(strings.ToLower(main), "@xpath:") || strings.HasPrefix(strings.ToLower(main), "@json:") || strings.HasPrefix(main, "//") || strings.HasPrefix(main, "$.") || strings.HasPrefix(main, "$[")
		if expansion != nil && !explicitSelector && (!strings.Contains(sr.rule, "##") || literalExpansionPrefix(main, body[:expansion[0]])) {
			sr.mode = ModeRegex
			sr.literal = true
			sr.fromTemplate = template != nil
		} else if dollarPattern.MatchString(body) {
			// $n 回填 → 字面量（结果已回填，不再做正则匹配）。
			sr.mode = ModeRegex
			sr.literal = true
		}
	}
	sr.traceMode = traceModeString(sr.mode, explicitCSS, sr.fromTemplate)
	return nil
}

// An unquoted top-level comma starts another assignment only when a key
// follows. Selector lists otherwise belong to the existing value.
var putAssignment = regexp.MustCompile("^[[:space:]]*(\"(?:[^\"\\\\]|\\\\.)*\"|[\\p{L}\\p{N}_$.-]+)[[:space:]]*:")

func takeLeadingPuts(rule string, vars *[]putEntry) string {
	const prefix = "@put:{"
	for len(rule) >= len(prefix) && strings.EqualFold(rule[:len(prefix)], prefix) {
		body := rule[len(prefix):]
		end, commas := putBlockEnd(body)
		if end <= 0 {
			// Leave empty or malformed blocks to the existing rule handling.
			break
		}
		body = body[:end]
		start := 0
		for _, next := range append(commas, end) {
			if next < end && !putAssignment.MatchString(body[next+1:]) {
				continue
			}
			entry := body[start:next]
			if key := putAssignment.FindStringSubmatchIndex(entry); key != nil {
				*vars = append(*vars, putEntry{putValue(entry[key[2]:key[3]]), putValue(entry[key[1]:])})
			} else if key, value, ok := strings.Cut(entry, ":"); ok && strings.TrimSpace(key) != "" {
				*vars = append(*vars, putEntry{putValue(key), putValue(value)})
			}
			start = next + 1
		}
		rule = strings.TrimSpace(rule[len(prefix)+end+1:])
	}
	return rule
}

// putBlockEnd scans once. Brackets, quotes and escapes keep delimiters
// inside the child rule from ending the variable block or its assignment.
func putBlockEnd(body string) (int, []int) {
	var closing []byte
	var quote byte
	var commas []int
	for i := 0; i < len(body); i++ {
		c := body[i]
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
		case '{':
			closing = append(closing, '}')
		case '[':
			closing = append(closing, ']')
		case '(':
			closing = append(closing, ')')
		case '}', ']', ')':
			if c == '}' && len(closing) == 0 {
				return i, commas
			}
			if len(closing) == 0 || closing[len(closing)-1] != c {
				return -1, nil
			}
			closing = closing[:len(closing)-1]
		case ',':
			if len(closing) == 0 {
				commas = append(commas, i)
			}
		}
	}
	return -1, nil
}

func putValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "\"") {
		var decoded string
		if json.Unmarshal([]byte(value), &decoded) == nil {
			return decoded
		}
	}
	return strings.Trim(value, "\"")
}

// A standalone expansion or a relative URL prefix can produce a value before
// replacement. Interpolated selectors retain their existing selector mode.
func literalExpansionPrefix(raw, prefix string) bool {
	if prefix == "" {
		return strings.HasPrefix(raw, "{{") || strings.HasPrefix(asciiLower(raw), "@get:")
	}
	return strings.HasPrefix(raw, "/") && strings.HasSuffix(prefix, "/") &&
		!strings.HasPrefix(prefix, "//") && !strings.ContainsAny(prefix, "[]()")
}

// hasCSSPrefix 判断规则是否为显式 CSS 前缀（@css: / @@）。
func hasCSSPrefix(rule string) bool {
	return hasNamedCSSPrefix(rule) ||
		strings.HasPrefix(rule, "@@")
}

func hasNamedCSSPrefix(rule string) bool {
	return len(rule) >= len("@css:") && strings.EqualFold(rule[:len("@css:")], "@css:")
}

// traceModeString 把内部 Mode 映射为 DebugStep.mode 枚举。
func traceModeString(m Mode, explicitCSS, fromTemplate bool) string {
	switch m {
	case ModeJS:
		return "js"
	case ModeXPath:
		return "xpath"
	case ModeJSON:
		return "json"
	case ModeRegex:
		if fromTemplate {
			return "template"
		}
		return "regex"
	default:
		if explicitCSS {
			return "css"
		}
		return "default"
	}
}

// detectMode 识别规则模式并剥离模式前缀。
func detectMode(rule string) (Mode, string) {
	switch {
	case hasNamedCSSPrefix(rule):
		return ModeDefault, rule[5:]
	case strings.HasPrefix(rule, "@@"):
		return ModeDefault, rule[2:]
	case strings.HasPrefix(rule, "@XPath:") || strings.HasPrefix(rule, "@xpath:"):
		return ModeXPath, rule[7:]
	case strings.HasPrefix(rule, "@Json:") || strings.HasPrefix(rule, "@json:"):
		return ModeJSON, rule[6:]
	case strings.HasPrefix(rule, "$.") || strings.HasPrefix(rule, "$["):
		return ModeJSON, rule
	case strings.HasPrefix(rule, "/"):
		return ModeXPath, rule
	case strings.HasPrefix(rule, ":"):
		return ModeRegex, rule[1:]
	default:
		return ModeDefault, rule
	}
}

const maxMakeUpOutputBytes = 16 << 20

// makeUp expands only slots in the original author rule. A returned value
// never participates in recognition of a later template or variable slot.
func (e *Engine) makeUp(ctx context.Context, rule string, result []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	content := ""
	if len(result) > 0 {
		content = result[0]
	}
	var out strings.Builder
	last := 0
	write := func(value string) bool {
		if len(value) > maxMakeUpOutputBytes-out.Len() {
			return false
		}
		out.WriteString(value)
		return true
	}
	overflow := fmt.Errorf("%w: template expansion exceeds %d bytes", sandbox.ErrRuleExecution, maxMakeUpOutputBytes)
	for _, m := range makeUpPattern.FindAllStringSubmatchIndex(rule, -1) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		value := rule[m[0]:m[1]]
		switch {
		case m[2] >= 0:
			value = e.GetVariable(rule[m[2]:m[3]])
		case m[4] >= 0:
			var err error
			value, err = e.evalTemplate(ctx, rule[m[4]:m[5]], content)
			if err != nil {
				return "", err
			}
		default:
			n := 0
			for _, c := range value[1:] {
				n = n*10 + int(c-'0')
			}
			if n < len(result) {
				value = result[n]
			}
		}
		if !write(rule[last:m[0]]) || !write(value) {
			return "", overflow
		}
		last = m[1]
	}
	if !write(rule[last:]) {
		return "", overflow
	}
	return strings.TrimSpace(out.String()), nil
}

// evalTemplate 求值 {{...}} 内容：优先 Fast-Path，否则回落 sandbox。
func (e *Engine) evalTemplate(ctx context.Context, expr, content string) (string, error) {
	expr = strings.TrimSpace(expr)
	if isRule(expr) {
		return e.Eval(ctx, expr, content)
	}
	vars := e.stepVariables(content)
	if s, ok := fastPath(expr, vars); ok {
		return s, nil
	}
	if e.sb == nil {
		return "", sandbox.ErrRuleExecution
	}
	return e.sb.Eval(ctx, expr, vars)
}

// stepVariables keeps rule variables available while binding result to this step.
func (e *Engine) stepVariables(input any) map[string]any {
	vars := make(map[string]any, len(e.vars)+1)
	for k, v := range e.vars {
		vars[k] = v
	}
	vars["result"] = input
	return vars
}

// evalMode 按模式求值规则体，返回列表结果。
func (e *Engine) evalMode(ctx context.Context, mode Mode, rule string, result []string, nodeResult *any, slotContent string) ([]string, error) {
	content := ""
	if len(result) > 0 {
		content = result[0]
	}
	switch mode {
	case ModeJS:
		var stepInput any = content
		if nodeResult != nil {
			stepInput = *nodeResult
		}
		if e.sb == nil {
			return nil, sandbox.ErrRuleExecution
		}
		program, vars, err := e.bindJSDataSlots(ctx, rule, slotContent, stepInput)
		if err != nil {
			return nil, err
		}
		out, err := e.sb.Eval(ctx, program, vars)
		if err != nil {
			return nil, err
		}
		return []string{out}, nil
	case ModeXPath:
		return evalXPath(rule, content)
	case ModeJSON:
		return evalJSON(rule, content)
	case ModeRegex:
		return evalRegex(rule, content)
	default:
		return evalCSS(rule, content)
	}
}

// isRule 判断 {{...}} 内表达式是否为嵌套规则而非 JS。
func isRule(expr string) bool {
	return strings.HasPrefix(expr, "@") ||
		strings.HasPrefix(expr, "$.") ||
		strings.HasPrefix(expr, "$[") ||
		strings.HasPrefix(expr, "//")
}

// splitReplace 按 ## 切分规则体：body##replaceRegex##replacement##first。
func splitReplace(rule string) (body, repl, replacement string, first bool) {
	rawBody, rest, ok := strings.Cut(rule, "##")
	body = strings.TrimSpace(rawBody)
	if !ok {
		return
	}
	repl, rest, ok = strings.Cut(rest, "##")
	if ok {
		replacement, _, first = strings.Cut(rest, "##")
	}
	return
}

// applyReplace 对列表逐项做正则替换。re 为 RE2 语法（与 Legado Java 正则存在
// 差异，仅支持 RE2 子集）。
func applyReplace(list []string, re, replacement string, first bool) []string {
	rege, err := compileCachedRegexp(re)
	if err != nil {
		return list
	}
	remaining := maxMakeUpOutputBytes
	out := make([]string, 0, min(len(list), 4096))
	for _, s := range list {
		next, _, capped := replacebudget.Apply(rege, s, replacement, remaining, first)
		if capped || len(next) > remaining {
			return list // never publish a partially replaced result
		}
		out = append(out, next)
		remaining -= len(next)
	}
	return out
}
