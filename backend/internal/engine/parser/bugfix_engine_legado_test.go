package parser

import "testing"

func TestBatch4YLB011JavaScriptLiteralSyntax(t *testing.T) {
	e := newTestEngine()
	for _, c := range []struct{ rule, input, want string }{
		{`@js:result.replace("##", "")`, "a##b", "ab"},
		{`<js>var s="@put:{x:1}"; s + "##ok"</js>`, "", "@put:{x:1}##ok"},
		{`<js>result.replace(/##/,"") /* ## */</js>`, "a##b", "ab"},
	} {
		t.Run(c.rule, func(t *testing.T) {
			got, err := e.Eval(t.Context(), c.rule, c.input)
			if err != nil || got != c.want {
				t.Fatal(got, err)
			}
		})
	}
}
func TestBatch4YLB012InlineJSField(t *testing.T) {
	e := newTestEngine()
	nodes, err := e.EvalListNodes(t.Context(), ".book", `<div class="book"><div class="title">old</div></div>`)
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	rule := `div.title<js>"1 < 2 &copy; <p>A</p>"</js>`
	for _, fn := range []func() (string, error){func() (string, error) { return e.EvalField(t.Context(), nodes[0], rule) }, func() (string, error) { return e.EvalContent(t.Context(), nodes[0], rule) }} {
		got, err := fn()
		if err != nil || got != "1 < 2 &copy; <p>A</p>" {
			t.Errorf("%q %v", got, err)
		}
	}
}
func TestBatch4YLB014PutReadInJS(t *testing.T) {
	e := newTestEngine()
	e.SetVariable("key", "book")
	e.SetVariableAny("page", 2)
	got, err := e.Eval(t.Context(), `@put:{bookId:".id@text"}@js:java.get("bookId") + ":" + java.get("key") + ":" + java.get("page")`, `<div class="id">ID</div>`)
	if err != nil || got != "ID:book:2" {
		t.Fatal(got, err)
	}
}
func TestBatch4YLB028PutPipelineOrder(t *testing.T) {
	for i := 0; i < 40; i++ {
		e := newTestEngine()
		for _, c := range []struct{ rule, input, want string }{
			{`<js>"<h1>New</h1>"</js>@put:{t:"h1@text"}@get:{t}`, "<h1>Old</h1>", "New"},
			{`@put:{id:"a@href", next:"/book/@get:{id}"}@get:{next}`, `<a href="7">Title</a>`, "/book/7"},
			{`@put:{id:"a@href", id:"/book/@get:{id}"}@get:{id}`, `<a href="7">Title</a>`, "/book/7"},
			{`a@text@put:{id:"a@href", next:"/book/@get:{id}"}<js>java.get("next")</js>`, `<a href="7">Title</a>`, "/book/7"},
		} {
			got, err := e.Eval(t.Context(), c.rule, c.input)
			if err != nil || got != c.want {
				t.Errorf("%s got %q %v", c.rule, got, err)
			}
		}
	}
}
