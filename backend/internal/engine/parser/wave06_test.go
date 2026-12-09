package parser

import (
	"errors"
	"slices"
	"testing"
)

func TestWave06JSONPath(t *testing.T) {
	const object = `{"data":[{"name":"one"},{"other":"missing"},{"name":"two"}],"nested":{"name":"nested"},"empty":[]}`
	const array = `[{"name":"first"},{"name":"second"}]`
	e := New(nil)
	for _, tc := range []struct {
		name, rule, input string
		want              []string
	}{
		{"projection", "$.data[*].name", object, []string{"one", "two"}},
		{"root_array", "$[*]", array, []string{`{"name":"first"}`, `{"name":"second"}`}},
		{"root_index", "$[0].name", array, []string{"first"}},
		{"object_index", "$.data[2].name", object, []string{"two"}},
		{"explicit_gjson", "@json:data.#.name", object, []string{"one", "two"}},
		{"nested", "$.nested.name", object, []string{"nested"}},
		{"empty_array", "$.empty[*]", object, nil},
		{"missing", "$.data[*].absent", object, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(t.Context(), tc.rule, tc.input)
			if !slices.Equal(got, tc.want) || err != nil {
				t.Fatalf("result=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("node_list_and_next_url", func(t *testing.T) {
		nodes, err := e.EvalListNodes(t.Context(), "$[*]", array)
		if err != nil || len(nodes) != 2 {
			t.Errorf("nodes=%d err=%v, want two JSON nodes", len(nodes), err)
		} else {
			for i, want := range []string{"first", "second"} {
				got, err := e.EvalField(t.Context(), nodes[i], "name")
				if got != want || err != nil {
					t.Errorf("item %d=%q err=%v want=%q", i, got, err, want)
				}
			}
		}
		got, err := e.EvalNextURL(t.Context(), "$[0].next", `[{"next":"/page/2"}]`)
		if got != "/page/2" || err != nil {
			t.Errorf("next URL=%q err=%v", got, err)
		}
	})
}

func TestWave06CSSAttributeAt(t *testing.T) {
	const doc = `<article><a data-key="a@b" href="/one">One</a><a data-key="a@b" href="/two">Two</a></article>`
	e := New(nil)
	node, err := NewHTMLDocumentNode(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"double_quotes", `article@a[data-key="a@b"]@text`, []string{"One", "Two"}},
		{"single_quotes", `a[data-key='a@b']@href`, []string{"/one", "/two"}},
		{"no_getter", `a[data-key='a@b']`, []string{"One", "Two"}},
		{"normal", "a@text", []string{"One", "Two"}},
		{"invalid_selector", "a:unknownpseudo@text", nil},
		{"empty_match", "aside@text", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(t.Context(), tc.rule, doc)
			if !slices.Equal(got, tc.want) || err != nil {
				t.Fatalf("values=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
	t.Run("field_list_and_content", func(t *testing.T) {
		field, err := e.EvalField(t.Context(), node, `a[data-key='a@b']@href`)
		if field != "/one" || err != nil {
			t.Errorf("scalar=%q err=%v", field, err)
		}
		nodes, err := e.EvalListNodes(t.Context(), `a[data-key="a@b"]`, doc)
		if len(nodes) != 2 || err != nil {
			t.Errorf("list nodes=%d err=%v", len(nodes), err)
		}
		content, err := e.EvalContent(t.Context(), node, `a[data-key="a@b"]@text`)
		if content != "One\nTwo" || err != nil {
			t.Errorf("content=%q err=%v", content, err)
		}
	})
}

func TestWave06RegexSyntax(t *testing.T) {
	e := newTestEngine()
	for _, rule := range []string{":[z-a]", ":[z-a]<js>result</js>"} {
		t.Run(rule, func(t *testing.T) {
			_, err := e.EvalList(t.Context(), rule, "v1 v2")
			if !errors.Is(err, ErrRuleSyntax) {
				t.Fatalf("error=%v, want ErrRuleSyntax", err)
			}
		})
	}
	for _, tc := range []struct {
		rule string
		want []string
	}{
		{`:v(\d)`, []string{"1", "2"}},
		{`:z\d`, nil},
	} {
		got, err := e.EvalList(t.Context(), tc.rule, "v1 v2")
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("rule=%s values=%q err=%v, want %q", tc.rule, got, err, tc.want)
		}
	}
}

func TestWave06XPathWhitespace(t *testing.T) {
	html := "<main><div>\n  </div><p>  one two  </p><p> three four </p></main>"
	e := New(nil)
	for _, tc := range []struct {
		name, rule string
		want       []string
	}{
		{"indentation_falls_back", "//div/text()||//p/text()", []string{"  one two  ", " three four "}},
		{"missing_falls_back", "//aside/text()||//p/text()", []string{"  one two  ", " three four "}},
		{"nonempty_first", "//p/text()||//div/text()", []string{"  one two  ", " three four "}},
		{"standalone", "//p/text()", []string{"  one two  ", " three four "}},
		{"no_match", "//aside/text()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvalList(t.Context(), tc.rule, html)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("values=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}
}

func TestWave06GoldenFixture(t *testing.T) {
	t.Run("same_node_variables", func(t *testing.T) {
		var sample legadoSample
		sample.Rule.BookList = "article"
		sample.Rule.Name = `@put:{u:a@href}a@text`
		sample.Rule.BookURL = `@js: if (typeof u === "undefined") throw new Error("missing item variable"); u`
		if ok, reason := evaluateSample(t.Context(), newTestEngine(), sample, `<article><a href="/one">One</a></article>`); !ok {
			t.Fatalf("evaluation failed: %s", reason)
		}
	})
	t.Run("double_dot_classification", func(t *testing.T) {
		if hasRecursiveDescent("article", `a[href="../book"]@text`, "a@href") {
			t.Error("relative CSS attribute was incorrectly skipped as JSON recursive descent")
		}
		if !hasRecursiveDescent("$.items[*]", "$..name", "$.url") {
			t.Error("explicit JSON recursive descent must remain unsupported")
		}
	})
	t.Run("img_src", func(t *testing.T) {
		node, err := NewHTMLDocumentNode(cssSink("img@src", "https://fixture.invalid/cover"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := New(nil).EvalField(t.Context(), node, "img@src")
		if got != "https://fixture.invalid/cover" || err != nil {
			t.Fatalf("src=%q err=%v", got, err)
		}
	})
}
