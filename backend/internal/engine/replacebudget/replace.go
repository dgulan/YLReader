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
		if len(repl) > expandBudget || dollar > 0 && hit[1]-hit[0] > (expandBudget-len(repl))/dollar {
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
