package replacebudget

import (
	"regexp"
	"testing"
)

func TestOrdinaryReplacementBudget(t *testing.T) {
	cases := []struct {
		name, pattern, source, replacement, want string
		output, index, expand                    int
		first, matched, capped                   bool
	}{
		{"exact", "(B)", "AB", "${1}X", "ABX", 3, 512, 100, false, true, false},
		{"resultFallback", "B", "AB", "XX", "AB", 2, 512, 100, false, false, true},
		{"indexFallback", "a", "aaa", "b", "aaa", 32, 160, 100, false, false, true},
		{"expansionFallback", "(cat)", "cat", "${1}", "cat", 32, 512, 5, false, false, true},
		{"firstBoundary", `\B(cat)\b`, "scat cat", "[${1}]", "s[cat] cat", 32, 512, 100, true, true, false},
		{"ordinaryNoMatch", "B", "AA", "C", "AA", 32, 512, 100, false, false, false},
		{"dollarLiteral", "B", "AB", "$$", "A$", 32, 512, 100, false, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, found, capped := apply(regexp.MustCompile(c.pattern), c.source, c.replacement, c.output, c.index, c.expand, c.first)
			if got != c.want || found != c.matched || capped != c.capped {
				t.Fatalf("result=%q matched=%v capped=%v", got, found, capped)
			}
		})
	}
}
