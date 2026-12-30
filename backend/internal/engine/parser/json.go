package parser

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"

	"yreader/backend/internal/engine/sandbox"
)

var (
	jsonPathToken = regexp.MustCompile(`"(?:\\.|[^"\\])*"|\[[ \t]*"[\p{Han}\p{L}0-9_][\p{Han}\p{L}\p{M}0-9_.-]*(?: +[\p{Han}\p{L}\p{M}0-9_.-]+)*"[ \t]*\]|\[[ \t]*(?:\*|\d+)[ \t]*\]`)
)

// evalJSON 用 gjson 求值 JSONPath 规则（@Json: 或 `$.`/`$[` 前缀），支持
// && / || / %% 组合。数组结果逐项展开。
func evalJSON(rule, content string) ([]string, error) {
	rule = strings.TrimSpace(rule)
	if rule == "" {
		if len(content) > maxParsedOutputBytes {
			return nil, sandbox.ErrSandboxOutputLimit
		}
		return []string{content}, nil
	}
	// Jayway 递归下降（`..`）在 gjson 中没有等价语义，静默降级会产出
	// 虚假匹配且无法诊断；此处显式拒绝，由上层统一归为 unsupported_rule。
	if hasJSONRecursiveDescent(rule) {
		return nil, fmt.Errorf("%w: recursive descent '..' is not supported", sandbox.ErrUnsupportedRule)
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
		temp, used, err := jsonSegmentBounded(content, toGJSONPath(seg), budget)
		if err != nil {
			return nil, err
		}
		if op == "||" {
			// Empty scalar text cannot satisfy a fallback, but 0 and false can.
			// Keep the values (including positions) of a successful group.
			hasValue := false
			for _, value := range temp {
				if strings.TrimSpace(value) != "" {
					hasValue = true
					break
				}
			}
			if !hasValue {
				continue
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

// toGJSONPath 把 Legado JSONPath（`$.`/`$[` 前缀、`[0]` 索引、`[*]` 数组展开）
// 转成 gjson 路径。终端通配符使用 #.@this 投影数组元素。
// 递归下降 `..` 由调用方先行拒绝，这里不做任何静默降级。
func toGJSONPath(rule string) string {
	rule = strings.TrimSpace(rule)
	rule = strings.TrimPrefix(strings.TrimPrefix(rule, "$"), ".")
	// Plain member paths do not need either bracket rewrite.
	if !strings.Contains(rule, "[") {
		return strings.TrimPrefix(rule, ".")
	}
	lastBracket := strings.LastIndexByte(rule, '[')
	terminalWildcard := strings.HasSuffix(rule, "]") && lastBracket >= 0 && strings.Trim(rule[lastBracket+1:len(rule)-1], " \t") == "*"
	// Quoted filter operands are literal values, not array path operators.
	rule = jsonPathToken.ReplaceAllStringFunc(rule, func(token string) string {
		if token[0] == '"' {
			return token
		}
		inner := strings.Trim(token[1:len(token)-1], " \t")
		switch {
		case inner[0] == '"':
			// These restricted quoted members are literal keys, not dot paths.
			return "." + strings.ReplaceAll(inner[1:len(inner)-1], ".", `\.`)
		case inner == "*":
			return ".#"
		default:
			return "." + inner
		}
	})
	if terminalWildcard {
		rule += ".@this"
	}
	return strings.TrimPrefix(rule, ".")
}

// jsonSegment 用 gjson 提取单个 JSONPath，数组展开为多值。
func jsonSegment(content, path string) []string {
	out, _, err := jsonSegmentBounded(content, path, maxParsedOutputBytes)
	if err != nil {
		return nil
	}
	return out
}

// jsonSegmentBounded 用 gjson 提取单个 JSONPath，数组展开为多值，并实时执行输出字节预算。
func jsonSegmentBounded(content, path string, maxBytes int) ([]string, int, error) {
	if maxBytes < 0 {
		return nil, 0, sandbox.ErrSandboxOutputLimit
	}
	res := gjson.Get(content, path)
	if !res.Exists() {
		return nil, 0, nil
	}
	if res.IsArray() {
		out := []string{}
		used := 0
		var limitErr error
		res.ForEach(func(_, item gjson.Result) bool {
			s := item.String()
			if len(s) > maxBytes-used {
				limitErr = sandbox.ErrSandboxOutputLimit
				return false
			}
			used += len(s)
			out = append(out, s)
			return true
		})
		if limitErr != nil {
			return nil, 0, limitErr
		}
		return out, used, nil
	}
	s := res.String()
	if len(s) > maxBytes {
		return nil, 0, sandbox.ErrSandboxOutputLimit
	}
	return []string{s}, len(s), nil
}

// hasJSONRecursiveDescent detects the unsupported path operator, not text
// inside a double-quoted GJSON filter string.
func hasJSONRecursiveDescent(rule string) bool {
	if !strings.Contains(rule, "..") {
		return false
	}
	quoted := false
	for i := 0; i < len(rule); i++ {
		switch rule[i] {
		case '\\':
			if quoted {
				i++
			}
		case '"':
			quoted = !quoted
		case '.':
			if !quoted && i+1 < len(rule) && rule[i+1] == '.' {
				return true
			}
		}
	}
	return false
}
