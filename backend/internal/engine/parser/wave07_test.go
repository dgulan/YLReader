package parser

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"yreader/backend/internal/engine/sandbox"
)

func TestWave07ListOrder(t *testing.T) {
	const body = `<ol class="a"><li><a href="/1">same</a></li><li class="hot"><a href="/2">same</a></li><li><a href="/3">third</a></li></ol><ol class="b"><li><a href="/4">fourth</a></li><li><a href="/5">fifth</a></li></ol>`
	const data = `{"a":[{"url":"/1"},{"url":"/2"},{"url":"/3"}],"b":[{"url":"/4"},{"url":"/5"}]}`
	for _, tc := range []struct {
		name, rule, input, field string
		want                     []string
	}{
		{"css_unequal", ".a li%%.b li", body, "a@href", []string{"/1", "/4", "/2", "/5", "/3"}},
		{"xpath_equal", "//ol[@class='a']/li[position()<=2]%%//ol[@class='b']/li", body, "a@href", []string{"/1", "/4", "/2", "/5"}},
		{"json_first_segment_bounds", "$.b[*]%%$.a[*]", data, "url", []string{"/4", "/1", "/5", "/2"}},
		{"css_overlap", ".a li&&li.hot", body, "a@href", []string{"/1", "/2", "/3"}},
		{"css_overlap_interleaved", ".a li%%li.hot", body, "a@href", []string{"/1", "/2", "/3"}},
		{"xpath_append", "//ol[@class='a']/li&&//ol[@class='b']/li", body, "a@href", []string{"/1", "/2", "/3", "/4", "/5"}},
		{"json_empty_left", "$.missing[*]%%$.b[*]", data, "url", []string{"/4", "/5"}},
		{"css_empty", ".none li%%.nil li", body, "a@href", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(nil)
			nodes, err := e.EvalListNodes(t.Context(), tc.rule, tc.input)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, node := range nodes {
				v, err := e.EvalField(t.Context(), node, tc.field)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, v)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("values=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestWave07SharedDOMCounterexample(t *testing.T) {
	const body = `<div class="box"><script>code</script><style>css</style><p>Text</p></div>`
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	sel := doc.Find(".box")
	original := RuleNode{Kind: NodeHTML, docNode: sel.Get(0)}
	wantClean := `<div class="box"><p>Text</p></div>`
	for i := 0; i < 2; i++ {
		if got := getResultLast(sel, "html"); !slices.Equal(got, []string{wantClean}) {
			t.Fatalf("cleaned=%q", got)
		}
		if got := original.OuterHTML(); got != body {
			t.Fatalf("source tree changed to %q", got)
		}
		if got := getResultLast(sel.Find("script,style"), "text"); !slices.Equal(got, []string{"code", "css"}) {
			t.Fatalf("later read=%q", got)
		}
	}
	got, err := New(nil).EvalList(t.Context(), ".box@html&&.box script@text&&.box style@text", body)
	if err != nil || !slices.Equal(got, []string{wantClean, "code", "css"}) {
		t.Fatalf("overlapping rules=%q err=%v", got, err)
	}
}

func TestWave07FieldPreflight(t *testing.T) {
	e := newTestEngine()
	e.SetVariable("id", "level")
	nodes, err := e.EvalListNodes(t.Context(), "$[*]", `[{"id":"42"}]`)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("JSON nodes=%v err=%v", nodes, err)
	}
	for _, tc := range []struct {
		rule, want string
		err        error
	}{
		{"/novel/@get:{id}", "/novel/level", nil},
		{`/novel/{{$.id}} ##\s+##`, "/novel/42", nil},
		{`id##(\d+)##id-$1`, "id-42", nil},
		{"@CSS:.title", "", sandbox.ErrUnsupportedRule},
		{"@cSs:.title", "", sandbox.ErrUnsupportedRule},
		{"//p/text()", "", sandbox.ErrUnsupportedRule},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			got, err := e.EvalField(t.Context(), nodes[0], tc.rule)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("value=%q err=%v want=%q %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestWave07ReplacementPipeline(t *testing.T) {
	e := newTestEngine()
	const data = `{"url":"http://fixture.invalid/p?a=1"}`
	e.SetVariable("selectorTarget", "/book")
	node, err := NewHTMLDocumentNode("<section><p>a</p><p>aa</p></section>")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, rule, source, want string }{
		{"json_capture", `$.url##^http://(.*)##https://$1`, data, "https://fixture.invalid/p?a=1"},
		{"template_then_clean", `{{$.url}}##\?.*##`, data, "http://fixture.invalid/p"},
		{"ordinary_capture", `:(a)(b)##(a)##$1$1`, "ab", "aa"},
		{"chapter_capture", `$.title##^(\d+)、##第$1章`, `{"title":"12、风起"}`, "第12章风起"},
		{"ordinary_body_reference", "prefix-$0", "data", "prefix-data"},
		{"selector_template", `@css:a[href="{{selectorTarget}}"]@text##item##book`, `<a href="/book">item</a>`, "book"},
		{"invalid_replace", `$.url##[##oops`, data, "http://fixture.invalid/p?a=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Eval(t.Context(), tc.rule, tc.source)
			if got != tc.want || err != nil {
				t.Fatalf("value=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("xpath_full_capture", func(t *testing.T) {
		rule := "//p/text()##a##[$0]"
		field, err := e.EvalField(t.Context(), node, rule)
		if field != "[a]" || err != nil {
			t.Errorf("field=%q err=%v", field, err)
		}
		body, err := e.EvalContent(t.Context(), node, rule)
		if body != "[a]\n[a][a]" || err != nil {
			t.Errorf("body=%q err=%v", body, err)
		}
	})
}

func TestWave07ComplexNextURL(t *testing.T) {
	e := newTestEngine()
	e.SetVariable("baseUrl", "https://fixture.invalid")
	e.SetVariable("page", "2")
	const page = `<a class="prev" href="/p1">P1</a><a rel="next" href="/p2?x=1&amp;y=2">P2</a>`
	for _, tc := range []struct{ name, rule, input, want string }{
		{"fallback", "a.next@href||a[rel=next]@href", page, "/p2?x=1&y=2"},
		{"append", "a[rel=next]@href&&a.prev@href", page, "/p2?x=1&y=2"},
		{"replace", `a[rel=next]@href##\?.*##`, page, "/p2"},
		{"trailing_js", `a[rel=next]@href<js>result.split("?")[0]</js>`, page, "/p2"},
		{"template", "{{baseUrl}}/p/{{page}}", page, "https://fixture.invalid/p/2"},
		{"regex_entities", `:href="([^"]+)"`, `<a href="/p2?x=1&amp;y=2">link</a>`, "/p2?x=1&y=2"},
		{"simple_css", "a.prev@href", page, "/p1"},
		{"simple_xpath", "//a[@rel='next']/@href", page, "/p2?x=1&y=2"},
		{"simple_json", "$.next", `{"next":"/p3"}`, "/p3"},
		{"empty", ".absent@href", page, ""},
		{"fragment", "a@href", `<a href="#">end</a>`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalNextURL(t.Context(), tc.rule, tc.input)
			if got != tc.want || err != nil {
				t.Fatalf("next=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("javascript_is_rejected", func(t *testing.T) {
		got, err := e.EvalNextURL(t.Context(), "a@href", `<a href="javascript:void(0)">end</a>`)
		if got != "" || !errors.Is(err, sandbox.ErrRuleExecution) {
			t.Fatalf("next=%q err=%v", got, err)
		}
	})
}

func TestWave07EscapedSelector(t *testing.T) {
	e := New(nil)
	const page = `<a title='x"@y||z' href="/dq">D</a><a title="x'@y&&z" href="/sq">S</a><a title='x\@y' href="/bs">B</a>`
	for _, tc := range []struct{ name, rule, want string }{
		{"double", `a[title="x\"@y||z"]@href`, "/dq"},
		{"single", `a[title='x\'@y&&z']@href`, "/sq"},
		{"backslash", `a[title="x\\@y"]@href`, "/bs"},
		{"ordinary", `a[href="/dq"]@href`, "/dq"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.Eval(t.Context(), tc.rule, page)
			if got != tc.want || err != nil {
				t.Fatalf("value=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	if _, err := e.Eval(t.Context(), `a[title="unterminated\"]@href`, page); !errors.Is(err, ErrRuleSyntax) {
		t.Errorf("incomplete selector error=%v", err)
	}
}

func TestWave07FirstReplacementContext(t *testing.T) {
	for _, tc := range []struct{ name, input, pattern, replacement, want string }{
		{"inside_word", "scat cat", `\B(cat)\b`, "[$1]", "s[cat] cat"},
		{"alternate_branch_groups", "xcat cat", `\B(?P<inside>cat)|\b(?P<whole>cat)\b`, "[$inside/$whole]", "x[cat/] cat"},
		{"real_start", "aa", "^a", "X", "Xa"},
		{"real_end", "aa", "a$", "X", "aX"},
		{"no_match", "scat", `\bcat\b`, "X", "scat"},
		{"empty", "abc", `\b`, "|", "|abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := applyReplace([]string{tc.input}, tc.pattern, tc.replacement, true)
			if !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("first=%q want=%q", got, tc.want)
			}
		})
	}
	if got := applyReplace([]string{"a a"}, "a", "X", false); !slices.Equal(got, []string{"X X"}) {
		t.Fatalf("global=%q", got)
	}
}
