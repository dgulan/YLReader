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
		{"chapter", `^(\d+)、`, "12、风起", "第$1章", "第12章风起", 14, 512, 100, false, true, false},
		{"escaped", "(x)", "x", "$$1章", "$1章", 32, 512, 100, false, true, false},
		{"escapedThenGroup", "(x)", "x", "$$$1章", "$x章", 32, 512, 100, false, true, false},
		{"braced", "(x)", "x", "${1}章", "x章", 32, 512, 100, false, true, false},
		{"whole", "x", "xx", "$0章", "x章x", 32, 512, 100, true, true, false},
		{"ten", "(a)(b)(c)(d)(e)(f)(g)(h)(i)(j)", "abcdefghij", "$10章", "j章", 32, 512, 100, false, true, false},
		{"missingTen", "(a)", "a", "$10章", "章", 32, 512, 100, false, true, false},
		{"named", "(?P<num>x)", "x", "$num/${num}章", "x/x章", 32, 512, 100, false, true, false},
		{"normalizedBudget", "(x)", "x", "$1章", "x", 32, 512, 7, false, false, true},
		{"exactBudget", "(x)", "x", "$1章", "x章", 4, 512, 8, false, true, false},
		{"outputBudget", "(x)", "x", "$1章", "x", 3, 512, 8, false, false, true},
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
