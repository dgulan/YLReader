package parser

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestOfflineCSSListEntryCapacity(t *testing.T) {
	eng := New(nil)
	ctx := context.Background()
	var html strings.Builder
	html.WriteString("<ol>")
	for i := 0; i < 96; i++ {
		fmt.Fprintf(&html, "<li class='chapter' data-id='%d'>第%d章</li>", i, i+1)
	}
	html.WriteString("</ol>")
	input := html.String()
	for _, tc := range []struct {
		rule              string
		size, start, step int
	}{
		{".chapter", 96, 0, 1}, {".chapter[*]", 96, 0, 1}, {".initial-miss || .chapter[2]", 1, 2, 1},
		{".chapter[2] && .chapter[0] && .chapter[2]", 2, 2, -2},
		{".chapter[-1]", 1, 95, 1}, {".chapter!0", 95, 1, 1},
	} {
		out, err := eng.EvalListNodes(ctx, tc.rule, input)
		if err != nil || len(out) != tc.size {
			t.Errorf("%q count %d error %v want %d", tc.rule, len(out), err, tc.size)
			continue
		}
		for i, node := range out {
			id := tc.start + i*tc.step
			if node.Attr("data-id") != fmt.Sprint(id) || node.Text() != fmt.Sprintf("第%d章", id+1) {
				t.Errorf("%q item %d unexpected", tc.rule, i)
				break
			}
		}
	}
	if t.Failed() {
		return
	}
	var nodes []RuleNode
	var err error
	n := testing.AllocsPerRun(60, func() { nodes, err = eng.EvalListNodes(ctx, ".chapter[*]", input) })
	if err != nil || len(nodes) != 96 {
		t.Fatalf("measured entry %v count %d", err, len(nodes))
	}
	t.Logf("ENTRY_ALLOC=%.2f", n)
	if b := os.Getenv("YL_FIXED_ALLOCATION_TARGET"); b != "" {
		max, err := strconv.ParseFloat(b, 64)
		if err != nil {
			t.Fatal(err)
		}
		if n > max {
			t.Errorf("CSS_LIST_BUDGET allocs/op=%.2f want <=%.2f", n, max)
		}
	}
}
