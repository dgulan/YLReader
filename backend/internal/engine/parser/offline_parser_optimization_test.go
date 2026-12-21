package parser

import (
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func TestOfflineDirectTextContract(t *testing.T) {
	const page = "<main><p class='part'> 前&nbsp;<b>子元素</b> 后<!--ignore-->尾 </p><p class='part'><i>nested only</i> </p><p class='part'> &amp; <i>skip</i>末　 </p></main>"
	root, err := NewHTMLDocumentNode(page)
	if err != nil {
		t.Fatal(err)
	}
	e := New(nil)
	for _, tc := range []struct{ rule, want string }{
		{".part@ownText", "前\u00a0 后尾\n& 末"},
		{".part@textNodes", "前\n后\n尾\n&\n末"},
		{"i@ownText", "nested only\nskip"},
		{".missing@textNodes", ""},
	} {
		got, err := e.EvalContent(t.Context(), root, tc.rule)
		if err != nil || got != tc.want {
			t.Errorf("field %q got %q err=%v want %q", tc.rule, got, err, tc.want)
		}
	}
	if got, err := e.EvalField(t.Context(), root, ".part@ownText"); err != nil || got != "前\u00a0 后尾" {
		t.Fatalf("first field=%q err=%v", got, err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	nodes := doc.Find(".part")
	for _, tc := range []struct {
		getter string
		want   []string
	}{
		{"ownText", []string{"前\u00a0 后尾", "& 末"}},
		{"textNodes", []string{"前\n后\n尾", "&\n末"}},
	} {
		if got := getResultLast(nodes, tc.getter); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("nodes %s=%q want %q", tc.getter, got, tc.want)
		}
	}
	if got := doc.Find("b").Text(); got != "子元素" {
		t.Fatal("nested source changed")
	}
}

func TestOfflineDirectTextAllocations(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<p>" + strings.Repeat(" 字 <b>x</b><!--fixture-->", 16) + "</p>"))
	if err != nil {
		t.Fatal(err)
	}
	nodes := doc.Find("p")
	for _, getter := range []string{"ownText", "textNodes"} {
		t.Run(getter, func(t *testing.T) {
			allocs := testing.AllocsPerRun(500, func() {
				if got := getResultLast(nodes, getter); len(got) != 1 {
					t.Fatalf("unexpected output %q", got)
				}
			})
			t.Logf("TEXT_ALLOC %s allocs/op=%.2f", getter, allocs)
			if allocs > 12 {
				t.Errorf("TEXT_BUDGET: %s want <=12 allocations, got %.2f", getter, allocs)
			}
		})
	}
}
