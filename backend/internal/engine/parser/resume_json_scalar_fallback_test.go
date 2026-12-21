package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestResumeJSONScalarFallback(t *testing.T) {
	e := New(nil)
	const doc = `{"null":null,"empty":"","space":"   ","ok":"chapter","zero":0,"false":false}`
	for _, c := range []struct {
		name, rule string
		want       []string
	}{
		{"null", "$.null || $.ok", []string{"chapter"}},
		{"empty", "$.empty || $.ok", []string{"chapter"}},
		{"blank", "$.space || $.ok", []string{"chapter"}},
		{"missing", "$.missing || $.ok", []string{"chapter"}},
		{"zero", "$.zero || $.ok", []string{"0"}},
		{"false", "$.false || $.ok", []string{"false"}},
		{"conjunction", "$.space && $.ok", []string{"   ", "chapter"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := e.EvalList(context.Background(), c.rule, doc)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("JSON scalar fallback: got %q, want %q, err %v", got, c.want, err)
			}
		})
	}
}

// TestAuditCO0201JSONArrayPositions exercises the existing JSON contract only.
func TestAuditCO0201JSONArrayPositions(t *testing.T) {
	e := New(nil)
	const doc = `{"mix":["   ","chapter","",0,false," "],"blank":["","  ","\t"],"empty":[],"normal":["one","two"],"other":["secondary","last"]}`
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"mixed-array-positions", "$.mix || $.other", []string{"   ", "chapter", "", "0", "false", " "}},
		{"mixed-wildcard-positions", "$.mix[*] || $.other[*]", []string{"   ", "chapter", "", "0", "false", " "}},
		{"numeric-bool-substantive", "$.mix[3] || $.other", []string{"0"}},
		{"all-blank-array", "$.blank || $.other", []string{"secondary", "last"}},
		{"all-blank-wildcard", "$.blank[*] || $.other", []string{"secondary", "last"}},
		{"empty-array", "$.empty || $.other", []string{"secondary", "last"}},
		{"no-substantive-alternative", "$.blank || $.empty", []string{}},
		{"all-normal", "$.normal || $.other", []string{"one", "two"}},
		{"standalone-blank-positions", "$.blank", []string{"", "  ", "\t"}},
		{"conjunction-positions", "$.blank && $.normal", []string{"", "  ", "\t", "one", "two"}},
		{"interleave-positions", "$.blank %% $.normal", []string{"", "one", "  ", "two", "\t"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(context.Background(), tc.rule, doc)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q; want %q; err %v", got, tc.want, err)
			}
		})
	}
}
