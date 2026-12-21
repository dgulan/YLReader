package textnorm

import (
	"fmt"
	"testing"
)

func TestOfflineChapterKeyFormatting(t *testing.T) {
	ref := func(input string) string {
		input = prepareLabel(input)
		rs := []rune(input)
		num, end, ok := findFirstNumber(rs)
		if !ok {
			return labelKey(input)
		}
		s := cleanChapterTitle(rs, end)
		if s == "" {
			return fmt.Sprintf("n:%d", num)
		}
		return fmt.Sprintf("n:%d:%s", num, s)
	}
	for _, s := range []string{"", " 第500000章  夜雪 ", "第500000章", "卷二十 风", "二十章", "卷万一", "1234567：续", "第００５章", "第一章e\u0301", "十字路口", "第0章", "第25回：梦", "第150章 \xff", "第500000章 " + string([]byte{0xff, 0xe1})} {
		if g, w := NormalizeChapter(s), ref(s); g != w {
			t.Errorf("%q -> %q want %q", s, g, w)
		}
	}
	if t.Failed() {
		return
	}
	var got, want string
	n := testing.AllocsPerRun(100, func() { got = NormalizeChapter("第500000章 夜雪") })
	old := testing.AllocsPerRun(100, func() { want = ref("第500000章 夜雪") })
	t.Logf("CHAPTER_FORMAT allocs/op=%.2f baseline_reference=%.2f", n, old)
	if got != want || n > old-1 {
		t.Errorf("CHAPTER_FORMAT_BUDGET got %q %.2f want %q <=%.2f", got, n, want, old-1)
	}
}
