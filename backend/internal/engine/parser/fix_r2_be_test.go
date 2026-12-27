package parser

import "testing"

func TestR2BE01NativeJSONPathTemplate(t *testing.T) {
	e := newTestEngine()
	e.SetVariable("idx", "1")
	for _, rule := range []string{`$.items[@get:{idx}].title`, `$["items"][@get:{idx}].title`} {
		got, err := e.Eval(t.Context(), rule, `{"items":[{"title":"first"},{"title":"second"}]}`)
		if err != nil || got != "second" {
			t.Errorf("rule=%s got=%q err=%v", rule, got, err)
		}
	}
}
func TestR2BE02StringPlus(t *testing.T) {
	e := newTestEngine()
	e.SetVariable("id", "00123")
	e.SetVariableAny("n", 2)
	for _, tc := range []struct{ expr, want string }{{"id + 1", "001231"}, {"1 + id", "100123"}, {"(id)+1", "001231"}, {"n+1", "3"}, {"id-1", "122"}, {"id*2", "246"}, {"id/3", "41"}} {
		got, err := e.Eval(t.Context(), "{{"+tc.expr+"}}", "")
		if err != nil || got != tc.want {
			t.Errorf("%s got=%q err=%v", tc.expr, got, err)
		}
	}
}
