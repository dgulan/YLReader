package parser

import (
	"context"
	"reflect"
	"testing"
)

func TestResumeCSSWhitespaceAlternative(t *testing.T) {
	e := New(nil)
	const markup = `<section><h2 class="empty">   </h2><h2 class="secondary">Chapter nine</h2><h2 class="primary">  Chapter eight  </h2></section>`
	for _, tc := range []struct {
		name, rule string
		values     []string
	}{
		{"ordinary-first", ".primary@text || .secondary@text", []string{"  Chapter eight  "}},
		{"empty-selector", ".missing@text || .secondary@text", []string{"Chapter nine"}},
		{"whitespace-fallback", ".empty@text || .secondary@text", []string{"Chapter nine"}},
		{"non-fallback-spacing", ".empty@text && .secondary@text", []string{"   ", "Chapter nine"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(context.Background(), tc.rule, markup)
			if err != nil || !reflect.DeepEqual(got, tc.values) {
				t.Errorf("ordinary CSS text fallback rule = %q, got=%q want=%q err=%v", tc.rule, got, tc.values, err)
			}
		})
	}
}

// TestAuditCO0201CSSResultGroups asserts the public list result including positions.
func TestAuditCO0201CSSResultGroups(t *testing.T) {
	e := New(nil)
	const doc = `<section><i class="mixed" data-v="   ">   </i><i class="mixed"> Chapter one </i><i class="mixed"> </i><i class="mixed">Chapter two</i><i class="blank"> </i><i class="blank">   </i><i class="normal">One</i><i class="normal">Two</i><i class="other" data-v="other">Secondary</i><i class="last">Last</i></section>`
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"mixed-explicit", ".mixed@text || .other@text", []string{"   ", " Chapter one ", " ", "Chapter two"}},
		{"mixed-default", ".mixed || .other", []string{"   ", " Chapter one ", " ", "Chapter two"}},
		{"all-blank", ".blank@text || .other@text", []string{"Secondary"}},
		{"blank-chain", ".missing@text || .blank@text || .last@text", []string{"Last"}},
		{"all-alternatives-blank", ".blank@text || .missing@text", []string{}},
		{"all-normal", ".normal@text || .other@text", []string{"One", "Two"}},
		{"standalone", ".blank@text", []string{" ", "   "}},
		{"conjunction", ".blank@text && .other@text", []string{" ", "   ", "Secondary"}},
		{"interleave", ".blank@text %% .normal@text", []string{" ", "One", "   ", "Two"}},
		{"attribute-fallback-unchanged", ".mixed@data-v || .other@data-v", []string{"   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(context.Background(), tc.rule, doc)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %q; want %q; err %v", got, tc.want, err)
			}
		})
	}
}
