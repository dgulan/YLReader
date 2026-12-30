package parser

import (
	"context"
	"fmt"
	"github.com/PuerkitoBio/goquery"
	"strings"
	"testing"
)

func TestOPT13SingleCSSChapterGroupAvoidsDuplicateWork(t *testing.T) {
	const n = 1200
	var page strings.Builder
	page.WriteString("<ol>")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&page, "<li class='chapter' id='c-%d'>chapter-%d</li>", i, i)
	}
	page.WriteString("</ol>")
	input := page.String()
	engine := New(nil)
	ctx := context.Background()
	t.Run("multi_group_overlap_still_keeps_first_occurrence", func(t *testing.T) {
		found, err := engine.EvalListNodes(ctx, "#c-3 && .chapter[0] && #c-3", input)
		if err != nil || len(found) != 2 || found[0].Attr("id") != "c-3" || found[1].Attr("id") != "c-0" {
			t.Fatalf("duplicate order changed: %v (%v)", found, err)
		}
	})
	t.Run("single_group_keeps_one_projection_only", func(t *testing.T) {
		if raceDetectorEnabled {
			t.Skip("exact allocation budget is disabled under -race instrumentation")
		}
		var observed, reference []RuleNode
		var err error
		got := testing.AllocsPerRun(16, func() { observed, err = engine.EvalListNodes(ctx, ".chapter", input) })
		if err != nil || len(observed) != n {
			t.Fatalf("actual list: %d %v", len(observed), err)
		}
		want := testing.AllocsPerRun(16, func() {
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(input))
			if err != nil {
				panic(err)
			}
			sel := selectElements(doc.Selection, ".chapter")
			reference = make([]RuleNode, 0, len(sel.Nodes))
			for _, node := range sel.Nodes {
				reference = append(reference, RuleNode{Kind: NodeHTML, docNode: node})
			}
		})
		for i, v := range reference {
			if observed[i].Attr("id") != v.Attr("id") || observed[i].Text() != v.Text() {
				t.Fatalf("chapter order changed at %d", i)
			}
		}
		t.Logf("1200 chapters: %.0f allocations (one projection %.0f)", got, want)
		if got > want+6 {
			t.Fatalf("OPT13_SINGLE_CSS_ALLOC: 1200 chapters cost %.0f vs %.0f expected projection", got, want)
		}
	})
}
