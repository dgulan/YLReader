package parser

import (
	"reflect"
	"testing"
)

func TestOPT03ExplicitNextRelOutsideContainers(t *testing.T) {
	const doc = `<main>
<a href="/a" rel="prev NEXT alternate">Continue</a>
<a href="/alt" rel="alternate">下一页</a>
<a href="/no-rel">下一页</a>
<section class="prenext">
  <a href="/b" rel="alternate">下一页</a>
  <a href="/c" rel="Next">Continue</a>
  <a href="/chapter" rel="NEXT">下一章</a>
</section>
<a href="/d" rel="next">Continue</a>
<a href="/wrong-token" rel="nextish">Continue</a>
<a rel="NEXT">No href</a>
</main>`
	document, err := NewHTMLDocumentNode(doc)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/a", "/b", "/c", "/d"}
	if got := document.ContentPaginationLinks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("explicit next-page candidates: got %q, want %q", got, want)
	}
}
