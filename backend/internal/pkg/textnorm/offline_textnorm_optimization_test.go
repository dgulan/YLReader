package textnorm

import (
	"golang.org/x/text/unicode/norm"
	"strings"
	"testing"
)

func TestOfflineZeroWidthContract(t *testing.T) {
	old := func(s string) string {
		var b strings.Builder
		b.Grow(len(s))
		for _, r := range s {
			if !isZeroWidth(r) {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	for _, in := range []string{"", "山海经", "ＡＢＣ・ 壹", "A\u200B\u030A", "\ufeff分\u2060行\u200d️", "\u200c\u200f\u00ad\u180e\u202b", "a\u00a0b\tc", "a\xffb", "\uFFFD\u200B\xff", "𠀀🦊", "\u00ad\x00"} {
		if got := stripZeroWidth(in); got != old(in) {
			t.Fatalf("strip %q = %q, want %q", in, got, old(in))
		}
		want := normalizeRe.ReplaceAllString(strings.ToLower(old(norm.NFKC.String(in))), "")
		if got := NormalizeBook(in); got != want {
			t.Fatalf("book %q = %q, want %q", in, got, want)
		}
		if got := NormalizeChapterTitle(in); got != want {
			t.Fatalf("volume %q = %q, want %q", in, got, want)
		}
	}
}

var asciiStableTextResult string

func TestOfflineZeroWidthAllocations(t *testing.T) {
	for _, s := range []string{"ascii-title", "山海正文", "𠀀诗集", "书籍\uFFFD"} {
		a := testing.AllocsPerRun(1000, func() { asciiStableTextResult = stripZeroWidth(s) })
		t.Logf("ZERO_ALLOC %q allocs/op=%.2f", s, a)
		if a != 0 || asciiStableTextResult != s {
			t.Errorf("ZERO_BUDGET: expected unmodified allocation-free output %q, got %q with %.2f", s, asciiStableTextResult, a)
		}
	}
}
