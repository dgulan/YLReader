package textnorm

import (
	"golang.org/x/text/unicode/norm"
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

func TestOfflineNormalizeBookKeyFiltering(t *testing.T) {
	oracle := regexp.MustCompile(`[[:space:][:punct:]，。、；：？！“”‘’（）《》【】〈〉「」『』…—～·　]+`)
	expected := func(s string) string {
		return oracle.ReplaceAllString(strings.ToLower(stripZeroWidth(norm.NFKC.String(s))), "")
	}
	check := func(s string) {
		w := expected(s)
		if g := NormalizeBook(s); g != w {
			t.Errorf("book %q -> %q want %q", s, g, w)
		}
		if g := NormalizeChapterTitle(s); g != w {
			t.Errorf("volume %q -> %q want %q", s, g, w)
		}
	}
	for r := rune(0); r < 512; r++ {
		check("ab" + string(r) + "书")
	}
	for _, s := range []string{"", "　，。、；：？！“”‘’（）《》【】〈〉「」『』…—～·", "山海经", "ｅｘａｍｐｌｅ！", "A\u200d\u202e\u2009Ｂ", "e\u0301…𠀀", "a\xffb", "⭐️", "图\u2003书"} {
		check(s)
	}
	rng := rand.New(rand.NewSource(555))
	for i := 0; i < 500; i++ {
		var b strings.Builder
		for j := 0; j < 32; j++ {
			b.WriteRune(rune(rng.Intn(0x110000)))
		}
		check(b.String())
	}
	if t.Failed() {
		return
	}
	var got string
	n := testing.AllocsPerRun(100, func() { got = NormalizeBook("山海经") })
	t.Logf("NORMALIZE_BOOK allocs/op=%.2f", n)
	if got != "山海经" || n > 1 {
		t.Errorf("NORMALIZE_BOOK_BUDGET allocs/op=%.2f, want <=1; output %q", n, got)
	}
}
