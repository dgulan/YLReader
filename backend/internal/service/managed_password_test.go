package service

import (
	"strings"
	"testing"
)

func TestManagedPasswordPolicyA21(t *testing.T) {
	cases := []struct {
		name, value string
		want        bool
	}{
		{"seven", "Abc1234", false},
		{"eight", "Abc12345", true},
		{"missing upper", "abcdefghijkl9", false},
		{"missing lower", "ABCDEFGHIJKL9", false},
		{"missing digit", "Abcdefghijkl", false},
		{"unicode codepoints", "Aa1😀界文好é", true},
		{"unicode seven", "Aa1😀界文好", false},
		{"unicode not ASCII upper", "Éa123456", false},
		{"allowed punctuation and space", "Aa1! xyZ", true},
		{"exact bytes", "Aa1" + strings.Repeat("é", 126) + "x", true},
		{"excess bytes", "Aa1" + strings.Repeat("é", 127), false},
		{"invalid UTF8", "Aa1valid\xff", false},
		{"NUL", "Aa1valid\x00", false},
		{"LF", "Aa1valid\n", false},
		{"CR", "Aa1valid\r", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ValidManagedPassword(c.value); got != c.want {
				t.Errorf("accepted=%v, want %v", got, c.want)
			}
		})
	}
}
