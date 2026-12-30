package parser

import (
	"reflect"
	"testing"
)

func TestOfflineSequenceContract(t *testing.T) {
	empty := combine([][]string{nil, {}}, "&&")
	if empty == nil || len(empty) != 0 {
		t.Fatalf("non-nil empty result wanted, got %#v", empty)
	}
	input := [][]string{{"甲", "乙"}, {}, {"丙"}, {"丁", "戊"}}
	joined := combine(input, "&&")
	if !reflect.DeepEqual(joined, []string{"甲", "乙", "丙", "丁", "戊"}) {
		t.Fatal(joined)
	}
	joined[0] = "changed"
	if input[0][0] != "甲" {
		t.Fatal("aliasing input")
	}
	if got := combine([][]string{{"a", "b"}, {"1"}}, "%%"); !reflect.DeepEqual(got, []string{"a", "1", "b"}) {
		t.Fatal(got)
	}
	e := New(nil)
	got, err := e.EvalList(t.Context(), "p.a@text&&p.b@text", "<p class='b'>b1</p><p class='a'>a1</p><p class='b'>b2</p>")
	if err != nil || !reflect.DeepEqual(got, []string{"a1", "b1", "b2"}) {
		t.Fatalf("ordinary CSS got=%v err=%v", got, err)
	}
}

var sequenceResult []string

func TestOfflineSequenceAllocations(t *testing.T) {
	if raceDetectorEnabled {
		t.Skip("exact allocation budget is disabled under -race instrumentation")
	}
	many := make([][]string, 32)
	for i := range many {
		many[i] = []string{"甲", "乙", "丙", "丁"}
	}
	a := testing.AllocsPerRun(1000, func() { sequenceResult = combine(many, "&&") })
	if len(sequenceResult) != 128 {
		t.Fatal(len(sequenceResult))
	}
	t.Logf("SEQ_ALLOC 32 ordered segments allocs/op=%.2f", a)
	if a > 1 {
		t.Errorf("SEQ_BUDGET: want <=1, got %.2f", a)
	}
}
