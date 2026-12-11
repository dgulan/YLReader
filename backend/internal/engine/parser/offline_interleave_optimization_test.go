package parser

import (
	"reflect"
	"strings"
	"testing"
)

func TestOfflineInterleaveCapacity(t *testing.T) {
	for _, tc := range []struct {
		in   [][]string
		want []string
	}{
		{nil, []string{}}, {[][]string{nil, {"x"}}, []string{}},
		{[][]string{{"a", "b"}, {"1"}, {"X", "Y", "Z"}}, []string{"a", "1", "X", "b", "Y"}},
		{[][]string{{"a"}, {"1", "2", "3"}}, []string{"a", "1"}},
	} {
		got := combine(tc.in, "%%")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v -> %v, want %v", tc.in, got, tc.want)
		}
	}
	v := [][]string{strings.Fields(strings.Repeat("a ", 32)), strings.Fields(strings.Repeat("b ", 16)), strings.Fields(strings.Repeat("c ", 64))}
	var got []string
	n := testing.AllocsPerRun(100, func() { got = combine(v, "%%") })
	t.Logf("INTERLEAVE allocs/op=%.2f", n)
	if len(got) != 80 || !reflect.DeepEqual(got[:3], []string{"a", "b", "c"}) || !reflect.DeepEqual(got[78:], []string{"a", "c"}) {
		t.Fatalf("output changed: %v", got)
	}
	got[0] = "different"
	if v[0][0] != "a" {
		t.Fatal("output aliases input")
	}
	if n != 1 {
		t.Errorf("INTERLEAVE_BUDGET allocs/op=%.2f, want 1", n)
	}
	odds := combine([][]int{{1, 2, 3}, {4, 5}}, "%%")
	if !reflect.DeepEqual(odds, []int{1, 4, 2, 5, 3}) {
		t.Fatalf("generic path: %v", odds)
	}
}
