package parser

import (
	"math/rand"
	"strings"
	"testing"
)

func TestOfflineParagraphJoinContract(t *testing.T) {
	parts := []string{"", " ", "\n\t", "　", "前", " \u2003𠀀\t 后  ", "  first\nline ", "中  间", "A\xff", " \u200b "}
	rng := rand.New(rand.NewSource(20261210))
	for j := 0; j < 200; j++ {
		input := make([]string, rng.Intn(38))
		var expect []string
		for i := range input {
			input[i] = parts[rng.Intn(len(parts))]
			if v := strings.TrimSpace(input[i]); v != "" {
				expect = append(expect, v)
			}
		}
		if got, want := joinContent(input), strings.Join(expect, "\n"); got != want {
			t.Fatalf("join %q = %q, want %q", input, got, want)
		}
	}
	if got := joinContent(nil); got != "" {
		t.Fatalf("nil result %q", got)
	}
	root, err := NewHTMLDocumentNode("<main><p>  第一行 </p><p> </p><p> &amp; 第二行 </p></main>")
	if err != nil {
		t.Fatal(err)
	}
	e := New(nil)
	if got, err := e.EvalContent(t.Context(), root, "p@textNodes"); err != nil || got != "第一行\n& 第二行" {
		t.Fatalf("content %q err=%v", got, err)
	}
	if got, err := e.EvalField(t.Context(), root, "p@textNodes"); err != nil || got != "第一行" {
		t.Fatalf("field %q err=%v", got, err)
	}
}

var paragraphJoinResult string

func TestOfflineParagraphJoinAllocations(t *testing.T) {
	for _, c := range []struct {
		name  string
		parts []string
		limit float64
	}{
		{"empty", []string{" ", "\n\t", "　"}, 0}, {"single", []string{" ", "　 只一段　", " "}, 0},
		{"several", []string{"甲", " ", "  乙\n二行 ", "丙"}, 1},
	} {
		a := testing.AllocsPerRun(1000, func() { paragraphJoinResult = joinContent(c.parts) })
		t.Logf("JOIN_ALLOC %s allocs/op=%.2f", c.name, a)
		if a > c.limit {
			t.Errorf("JOIN_BUDGET: %s expected <=%.2f got %.2f", c.name, c.limit, a)
		}
	}
}
