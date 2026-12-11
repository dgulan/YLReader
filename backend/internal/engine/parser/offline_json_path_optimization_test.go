package parser

import (
	"reflect"
	"testing"
)

func TestOfflineSimpleJSONPathAllocation(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"  $.book.title  ", "book.title"}, {"$[0].name", "0.name"}, {"$.books[*]", "books.#.@this"}, {"$.books[*].title", "books.#.title"}, {"$.姓名", "姓名"}, {"$.book[12].titles[1]", "book.12.titles.1"}, {"$.chapter[unknown]", "chapter[unknown]"}, {"$", ""},
	} {
		if got := toGJSONPath(tc.path); got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.path, got, tc.want)
		}
	}
	doc := `{"book":{"title":"山海"},"books":[{"title":"甲"},{"title":"乙"}]}`
	for _, tc := range []struct {
		rule string
		want []string
	}{
		{"$.book.title", []string{"山海"}},
		{"$.books[*].title", []string{"甲", "乙"}},
		{"$.missing || $.book.title", []string{"山海"}},
	} {
		got, err := evalJSON(tc.rule, doc)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q -> %q (%v), want %q", tc.rule, got, err, tc.want)
		}
	}
	if t.Failed() {
		return
	}
	var got string
	n := testing.AllocsPerRun(100, func() { got = toGJSONPath("  $.book.title  ") })
	t.Logf("JSON_PATH allocs/op=%.2f", n)
	if got != "book.title" || n != 0 {
		t.Errorf("JSON_PATH_BUDGET allocs/op=%.2f, want 0; result %q", n, got)
	}
}
