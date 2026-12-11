package parser

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestOfflineJSONListEntryCapacity(t *testing.T) {
	eng := New(nil)
	ctx := context.Background()
	ids := make([]string, 96)
	for i := range ids {
		ids[i] = fmt.Sprintf(`{"id":%d,"label":"第%d章"}`, i, i+1)
	}
	input := `{"chapters":[` + strings.Join(ids, ",") + `],"none":null,"singular":{"id":192}}`
	got, err := eng.EvalListNodes(ctx, "$.chapters", input)
	if err != nil || len(got) != 96 {
		t.Fatalf("%v count %d", err, len(got))
	}
	for i, node := range got {
		if node.Kind != NodeJSON || node.Raw() != ids[i] {
			t.Errorf("item %d changed: %q", i, node.Raw())
			break
		}
	}
	got, err = eng.EvalListNodes(ctx, "$.none || $.singular", input)
	if err != nil || len(got) != 1 || got[0].Raw() != `{"id":192}` {
		t.Fatalf("empty fallback not preserved: %v %v", got, err)
	}
	got, err = eng.EvalListNodes(ctx, "$.chapters[2] && $.chapters[4]", input)
	if err != nil || len(got) != 2 || got[0].Raw() != ids[2] || got[1].Raw() != ids[4] {
		t.Fatalf("indexed order: %v %v", got, err)
	}
	if t.Failed() {
		return
	}
	n := testing.AllocsPerRun(60, func() { got, err = eng.EvalListNodes(ctx, "$.chapters", input) })
	if err != nil || len(got) != 96 {
		t.Fatalf("measured entry %v count %d", err, len(got))
	}
	t.Logf("ENTRY_ALLOC=%.2f", n)
	if b := os.Getenv("YL_FIXED_ALLOCATION_TARGET"); b != "" {
		max, err := strconv.ParseFloat(b, 64)
		if err != nil {
			t.Fatal(err)
		}
		if n > max {
			t.Errorf("JSON_LIST_BUDGET allocs/op=%.2f want <=%.2f", n, max)
		}
	}
}
