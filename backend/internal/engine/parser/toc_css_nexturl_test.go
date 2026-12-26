package parser

import (
	"context"
	"fmt"
	"reflect"
	"testing"
)

func TestTOCCSSCompleteSlices(t *testing.T) {
	body := `<dl><dd>0</dd><dd>1</dd><dd>2</dd><dd>3</dd><dd>4</dd><dd>5</dd></dl><a href="http://x:80" data-id="1:2">literal</a><div id="literal!0:1">escaped</div>`
	for _, c := range []struct {
		rule string
		want []string
	}{
		{"dd!0:1:2:3@text", []string{"4", "5"}},
		{"dd!0:-1@text", []string{"1", "2", "3", "4"}},
		{"dd[4:]@text", []string{"4", "5"}},
		{"dd[:2]@text", []string{"0", "1", "2"}},
		{"dd[4:-1]@text", []string{"4", "5"}},
		{"dd[!0:3]@text", []string{"4", "5"}},
		{"dd[-1:0]@text", []string{"5", "4", "3", "2", "1", "0"}},
		{"dd[!0,1,-1]@text", []string{"2", "3", "4"}},
		{"dd[0,2:4]@text", []string{"0", "2", "3", "4"}},
		{"dd[-100:100]@text", []string{"0", "1", "2", "3", "4", "5"}},
		{"dd[99:100]@text", []string{}},
		{"dd[*]@text", []string{"0", "1", "2", "3", "4", "5"}},
		{`a[href="http://x:80"][data-id="1:2"]@text`, []string{"literal"}},
		{`#literal\!0\:1@text`, []string{"escaped"}},
		{"dd!0.1@text", []string{"2"}},
	} {
		t.Run(c.rule, func(t *testing.T) {
			got, e := evalCSS(c.rule, body)
			if e != nil {
				t.Fatal(e)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got=%q want=%q", got, c.want)
			}
			nodes, e := New(nil).EvalListNodes(context.Background(), c.rule[:len(c.rule)-len("@text")], body)
			if e != nil {
				t.Fatal(e)
			}
			if len(nodes) != len(c.want) {
				t.Fatalf("list-node count=%d, want=%d", len(nodes), len(c.want))
			}
		})
	}
}

func TestTOCCSSCompleteNextURLs(t *testing.T) {
	e := New(nil)
	ctx := context.Background()
	page := `<a href="#top">top</a><a href="/p?x=1&amp;y=2">1</a><a href="/p?x=1&amp;y=2">repeat</a><a href="/p2">2</a>`
	got, err := e.EvalNextURLs(ctx, "a@href", page)
	if err != nil || !reflect.DeepEqual(got, []string{"/p?x=1&y=2", "/p2"}) {
		t.Fatalf("decoded list=%q err=%v", got, err)
	}
	page += `<a href="javascript:void(0)">bad</a>`
	if got, err = e.EvalNextURLs(ctx, "a@href", page); err == nil || len(got) != 0 {
		t.Fatalf("invalid later URL accepted: %q %v", got, err)
	}
	first, err := e.EvalNextURL(ctx, "a@href", page)
	if err != nil || first != "/p?x=1&y=2" {
		t.Fatalf("legacy first-link changed: %q %v", first, err)
	}
}

func TestTOCCSSCompleteShortForwardRanges(t *testing.T) {
	for _, c := range []struct {
		n    int
		rule string
		want []string
	}{
		{5, "dd[12:]", []string{}},
		{5, "dd[!12:]", []string{"0", "1", "2", "3", "4"}},
		{5, "dd[:-10]", []string{}},
		{5, "dd[!:-10]", []string{"0", "1", "2", "3", "4"}},
		{3, "dd[4:-1]", []string{}},
		{3, "dd[4:-2]", []string{}},
		{5, "dd[0:-10]", []string{}},
		{5, "dd[-1:0]", []string{"4", "3", "2", "1", "0"}},
		{5, "dd[4:1]", []string{"4", "3", "2", "1"}},
		{5, "dd[-1:-3]", []string{"4", "3", "2"}},
		{5, "dd[:]", []string{"0", "1", "2", "3", "4"}},
	} {
		t.Run(c.rule, func(t *testing.T) {
			body := "<dl>"
			for i := 0; i < c.n; i++ {
				body += fmt.Sprintf("<dd>%d</dd>", i)
			}
			body += "</dl>"
			got, err := evalCSS(c.rule+"@text", body)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got=%q want=%q err=%v", got, c.want, err)
			}
		})
	}
}
