package parser

import (
	"fmt"
	"regexp"
)

// evalRegex 用 RE2 求值正则规则（`:` 前缀触发）。提取每个匹配的 group 1
// （无分组则取整个匹配）。
func evalRegex(rule, content string) ([]string, error) {
	if rule == "" {
		return []string{content}, nil
	}
	re, err := regexp.Compile(rule)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuleSyntax, err)
	}
	if re.NumSubexp() == 0 {
		return re.FindAllString(content, -1), nil
	}
	matches := re.FindAllStringSubmatchIndex(content, -1)
	if len(matches) == 0 {
		return nil, nil
	}
	out := make([]string, len(matches))
	for i, m := range matches {
		// Unmatched optional groups have a negative start and yield the empty string.
		if m[2] >= 0 {
			out[i] = content[m[2]:m[3]]
		}
	}
	return out, nil
}
