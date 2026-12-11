package parser

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestOfflineRegexNodeListEntry(t *testing.T) {
	eng := New(nil)
	ctx := context.Background()
	for _, tc := range []struct {
		rule, input string
		want        []string
	}{
		{":章[0-9]+", "章1，章2，章1", []string{"章1", "章2", "章1"}},
		{":章([0-9]+)", "章1，章2", []string{"1", "2"}},
		{":(甲)?乙", "乙甲乙", []string{"", "甲"}},
		{":a*", "bba", []string{"", "", "a"}},
		{":x+", "甲乙", []string{}},
	} {
		nodes, err := eng.EvalListNodes(ctx, tc.rule, tc.input)
		if err != nil || nodes == nil {
			t.Errorf("%q-> %v %v", tc.rule, nodes, err)
			continue
		}
		out := make([]string, 0, len(nodes))
		for _, node := range nodes {
			if node.Kind != NodeText {
				t.Fatal("node kind changed")
			}
			out = append(out, node.Text())
		}
		if !reflect.DeepEqual(out, tc.want) {
			t.Errorf("%q got %q want %q", tc.rule, out, tc.want)
		}
	}
	if _, err := eng.EvalListNodes(ctx, ":(", "x"); err == nil {
		t.Error("invalid regex accepted")
	}
	if t.Failed() {
		return
	}
	input := strings.Repeat("章42 ", 96)
	var nodes []RuleNode
	var err error
	n := testing.AllocsPerRun(60, func() { nodes, err = eng.EvalListNodes(ctx, ":章[0-9]+", input) })
	if err != nil || len(nodes) != 96 || nodes[95].Text() != fmt.Sprint("章", 42) {
		t.Fatalf("fixture %v %d", err, len(nodes))
	}
	t.Logf("ENTRY_ALLOC=%.2f", n)
	if b := os.Getenv("YL_FIXED_ALLOCATION_TARGET"); b != "" {
		max, err := strconv.ParseFloat(b, 64)
		if err != nil {
			t.Fatal(err)
		}
		if n > max {
			t.Errorf("REGEX_LIST_BUDGET allocs/op=%.2f want <=%.2f", n, max)
		}
	}
}
