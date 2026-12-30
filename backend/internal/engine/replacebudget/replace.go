// Package replacebudget bounds RE2 index collection and template expansion.
package replacebudget

import (
	"regexp"
	"strings"
)

const (
	MatchIndexBudget = 4 << 20
	ExpandBudget     = 16 << 20
)

// Apply preserves the input on budget refusal. A match limit on the original
// string preserves RE2 anchors and word boundaries, unlike slicing/restarting.
func Apply(re *regexp.Regexp, src, repl string, maxBytes int, first bool) (string, bool, bool) {
	return apply(re, src, repl, maxBytes, MatchIndexBudget, ExpandBudget, first)
}

// Go treats the suffix in "$1章" as part of a group name. Delimit the
// complete run of digits once per template, before budgeting each expansion.
func numericReferences(repl string, budget int) (string, bool) {
	extra := budget - len(repl)
	if extra < 0 {
		return "", false
	}
	var out strings.Builder
	start := 0
scan:
	for i := 0; i+1 < len(repl); i++ {
		if repl[i] != '$' {
			continue
		}
		switch next := repl[i+1]; {
		case next == '$':
			i++ // Escaped dollar, including the literal "$$1".
		case next == '{':
			end := strings.IndexByte(repl[i+2:], '}')
			if end < 0 {
				break scan
			}
			i += end + 2
		case next >= '0' && next <= '9':
			extra -= 2 // Account for both braces before allocating.
			if extra < 0 {
				return "", false
			}
			end := i + 2
			for end < len(repl) && repl[end] >= '0' && repl[end] <= '9' {
				end++
			}
			out.WriteString(repl[start : i+1])
			out.WriteByte('{')
			out.WriteString(repl[i+1 : end])
			out.WriteByte('}')
			start, i = end, end-1
		}
	}
	if start == 0 {
		return repl, true
	}
	out.WriteString(repl[start:])
	return out.String(), true
}

func apply(re *regexp.Regexp, src, repl string, maxBytes, indexBudget, expandBudget int, first bool) (string, bool, bool) {
	if maxBytes < 0 || indexBudget <= 0 || expandBudget <= 0 {
		return src, false, true
	}
	dollar := strings.Count(repl, "$")
	groups := 1
	if dollar != 0 {
		groups += re.NumSubexp()
	}
	// Overestimate each index row including slice/header and allocation overhead.
	if groups > (indexBudget-64)/16 {
		return src, false, true
	}
	maxMatches := indexBudget / (64 + 16*groups)
	if maxMatches < 1 {
		return src, false, true
	}
	n := maxMatches + 1
	if first {
		n = 1
	}
	var matches [][]int
	if groups > 1 {
		matches = re.FindAllStringSubmatchIndex(src, n)
	} else {
		matches = re.FindAllStringIndex(src, n)
	}
	if len(matches) > maxMatches {
		return src, false, true
	}
	if len(matches) == 0 {
		return src, false, false
	}
	if dollar > 0 {
		var ok bool
		repl, ok = numericReferences(repl, expandBudget)
		if !ok {
			return src, false, true
		}
	} else if len(repl) > expandBudget {
		return src, false, true
	}
	var b strings.Builder
	b.Grow(min(len(src), maxBytes, 64<<10))
	last := 0
	for _, hit := range matches {
		if hit[0]-last > maxBytes-b.Len() {
			return src, false, true
		}
		b.WriteString(src[last:hit[0]])
		// Each interpolation can reference at most one span of the match. Reject
		// an oversized conservative allocation estimate before calling ExpandString.
		if dollar > 0 && hit[1]-hit[0] > (expandBudget-len(repl))/dollar {
			return src, false, true
		}
		if dollar == 0 {
			if len(repl) > maxBytes-b.Len() {
				return src, false, true
			}
			b.WriteString(repl)
		} else {
			expanded := re.ExpandString(nil, repl, src, hit)
			if len(expanded) > maxBytes-b.Len() {
				return src, false, true
			}
			b.Write(expanded)
		}
		last = hit[1]
	}
	if len(src)-last > maxBytes-b.Len() {
		return src, false, true
	}
	b.WriteString(src[last:])
	return b.String(), true, false
}
