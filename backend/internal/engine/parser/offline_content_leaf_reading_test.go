package parser

import (
	"context"
	"fmt"
	"github.com/PuerkitoBio/goquery"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestOfflineLeafTextInReadingEntry(t *testing.T) {
	raw := `<p>  甲 </p><p>乙<b>丙</b>丁</p><p> </p><p></p><p>戊<!--注-->己</p><p>庚&amp;辛</p>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	got := getResultLast(doc.Find("p"), "text")
	want := []string{"  甲 ", "乙丙丁", " ", "戊己", "庚&辛"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("exact whitespace or nesting changed: %q want %q", got, want)
	}
	var h strings.Builder
	ss := make([]string, 128)
	for i := range ss {
		ss[i] = fmt.Sprintf("第%d段", i+1)
		fmt.Fprintf(&h, "<p> %s </p>", ss[i])
	}
	root, err := NewHTMLDocumentNode(h.String())
	if err != nil {
		t.Fatal(err)
	}
	e := New(nil)
	ctx := context.Background()
	w := strings.Join(ss, "\n")
	var body string
	n := testing.AllocsPerRun(60, func() { body, err = e.EvalContent(ctx, root, "p@text") })
	if err != nil || body != w {
		t.Errorf("entry text differs length %d want %d (%v)", len(body), len(w), err)
	}
	if t.Failed() {
		return
	}
	t.Logf("ENTRY_ALLOC=%.2f", n)
	if b := os.Getenv("YL_FIXED_ALLOCATION_TARGET"); b != "" {
		max, err := strconv.ParseFloat(b, 64)
		if err != nil {
			t.Fatal(err)
		}
		if n > max {
			t.Errorf("CONTENT_LEAF_BUDGET allocs/op=%.2f want <=%.2f", n, max)
		}
	}
}
