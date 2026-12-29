package parser

import (
	"fmt"
	"regexp"

	"yreader/backend/internal/engine/sandbox"
)

const (
	maxRegexMatches       = 20_000
	maxRegexSubmatchSlots = 200_000
	maxParsedOutputBytes  = 16 << 20
)

func regexMatchLimit(re *regexp.Regexp) int {
	slotsPerMatch := max(re.NumSubexp()+1, 1)
	limit := min(maxRegexSubmatchSlots/slotsPerMatch, maxRegexMatches)
	if limit < 1 {
		return 1
	}
	return limit
}

// evalRegex 用 RE2 求值正则规则（`:` 前缀触发）。提取每个匹配的 group 1
// （无分组则取整个匹配）。
func evalRegex(rule, content string) ([]string, error) {
	if rule == "" {
		if len(content) > maxParsedOutputBytes {
			return nil, sandbox.ErrSandboxOutputLimit
		}
		return []string{content}, nil
	}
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
		totalBytes := 0
		for _, match := range matches {
			if len(match) > maxParsedOutputBytes-totalBytes {
				return nil, sandbox.ErrSandboxOutputLimit
			}
			totalBytes += len(match)
		}
		return matches, nil
	}
	matches := re.FindAllStringSubmatchIndex(content, limit+1)
	if len(matches) > limit {
		return nil, sandbox.ErrSandboxOutputLimit
	}
	if len(matches) == 0 {
		return nil, nil
	}
	out := make([]string, len(matches))
	totalBytes := 0
	for i, m := range matches {
		// Unmatched optional groups have a negative start and yield the empty string.
		if m[2] >= 0 {
			value := content[m[2]:m[3]]
			if len(value) > maxParsedOutputBytes-totalBytes {
				return nil, sandbox.ErrSandboxOutputLimit
			}
			totalBytes += len(value)
			out[i] = value
		}
	}
	return out, nil
}
