package parser

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestOfflineRegexWithoutCaptures(t *testing.T) {
	for _, tc := range []struct {
		rule, content string
		want          []string
	}{
		{`甲|乙`, "甲乙甲", []string{"甲", "乙", "甲"}},
		{`(?m)^.`, "甲\n乙", []string{"甲", "乙"}},
		{`a*`, "bba", []string{"", "", "a"}},
		{`(甲)(乙)`, "甲乙", []string{"甲"}},
		{`(甲)?乙`, "乙甲乙", []string{"", "甲"}},
		{`x+`, "乙", nil},
		{"", "", []string{""}},
	} {
		got, err := evalRegex(tc.rule, tc.content)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q => %q (%v), want %q", tc.rule, got, err, tc.want)
		}
	}
	if _, err := evalRegex("(", "x"); !errors.Is(err, ErrRuleSyntax) {
		t.Errorf("want ErrRuleSyntax, got %v", err)
	}
	if t.Failed() {
		return
	}
	content := strings.Repeat("chapter 123; ", 32)
	var got []string
	var err error
	n := testing.AllocsPerRun(100, func() { got, err = evalRegex(`[0-9]+`, content) })
	t.Logf("REGEX_NOCAP allocs/op=%.2f", n)
	if len(got) != 32 || got[0] != "123" || got[31] != "123" || err != nil {
		t.Fatalf("match fixture changed: %q (%v)", got, err)
	}
	if n > 50 {
		t.Errorf("REGEX_NOCAP_BUDGET allocs/op=%.2f, want <=50", n)
	}
}
