// Package textnorm 提供书籍名 / 作者 / 章节标题的归一化，是业务写入的唯一主路径。
//
// 与 docs/schema.sql 中 normalize_book_key / books_fill_normalized_keys /
// chapter_title_key_fallback 的关系：
//   - SQL 版仅作运维回填与索引兜底；Go 版才是权威实现。
//   - Go 版在 SQL 版基础上增加 NFKC 与零宽字符清理，并额外支持中文数字章节号
//     （SQL 的 chapter_title_key_fallback 只识别阿拉伯数字）。此为 docs/architecture.md
//     §4.4 明确的有意设计差异，不得在审计中误判为不一致。
package textnorm

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// normalizeRe 与 schema.sql 的 normalize_book_key 字符类一致：
// 去空白（[:space:]）、ASCII 标点（[:punct:]）、以及 NFKC 不会折叠的 CJK 标点。
var normalizeRe = regexp.MustCompile(`[[:space:][:punct:]，。、；：？！“”‘’（）《》【】〈〉「」『』…—～·　]+`)

// authorPrefixRe 对齐 books_fill_normalized_keys 的前缀剥离：
// 行首「作者」或「著」+ 可选空白 + 可选冒号（ASCII 或全角）。
var authorPrefixRe = regexp.MustCompile(`^(?:作者|著)[[:space:]]*[:：]?`)

// authorSuffixRe 对齐 books_fill_normalized_keys 的后缀剥离（末尾「著」），
// 并额外覆盖括号形式（著）/（著）（SQL 版不处理括号，Go 版为超集）。
var authorSuffixRe = regexp.MustCompile(`[[:space:]]*(?:[（(][[:space:]]*著[[:space:]]*[)）]|著)[[:space:]]*$`)

// 中文数字：数字位与单位（十/百/千）。万/亿 超出「九千九百九十九」上限，识别但不解析。
var cnDigit = map[rune]int{
	'零': 0, '〇': 0,
	'一': 1, '二': 2, '两': 2, '兩': 2, '三': 3, '四': 4,
	'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
}

var cnUnit = map[rune]int{
	'十': 10, '百': 100, '千': 1000,
}

var cnLargeUnit = map[rune]bool{
	'万': true, '亿': true,
}

// NormalizeBook 归一化书籍名：NFKC → 去零宽 → 小写 → 去空白与标点。
func NormalizeBook(name string) string {
	return normalizeKey(name)
}

// NormalizeAuthor 清理输入后，剥离「作者[:：]/著」前缀与末尾「著/(著)/（著）」后缀。
func NormalizeAuthor(author string) string {
	a := prepareLabel(author)
	if strings.HasPrefix(a, "作者") || strings.HasPrefix(a, "著") {
		a = authorPrefixRe.ReplaceAllString(a, "")
	}
	// The suffix can only match when the literal marker is present.
	if strings.Contains(a, "著") {
		a = authorSuffixRe.ReplaceAllString(a, "")
	}
	return labelKey(a)
}

// NormalizeChapter 归一化普通可读章节标题（is_volume=false 时由调用方调用）。
//
// 输出三段式：
//   - 有章节号且有标题：'n:<int>:<clean_title>'
//   - 有章节号无标题：'n:<int>'
//   - 无章节号：纯归一化文本
//
// 章节号支持阿拉伯数字（首位数字、最长 6 位）与中文数字（一 ~ 九千九百九十九）。
// 罗马数字不解析为数字，回退为纯标题。
func NormalizeChapter(title string) string {
	title = prepareLabel(title)
	runes := []rune(title)
	num, end, ok := findFirstNumber(runes)
	if !ok {
		return labelKey(title)
	}
	clean := cleanChapterTitle(runes, end)
	var scratch [24]byte
	key := strconv.AppendInt(append(scratch[:0], "n:"...), int64(num), 10)
	if clean == "" {
		return string(key)
	}
	return string(key) + ":" + clean
}

// NormalizeChapterTitle 归一化卷名行（is_volume=true 时由调用方调用）。
// 只做纯文本归一化，不提取章节号、不产生 'n:' 前缀。
func NormalizeChapterTitle(title string) string {
	return normalizeKey(title)
}

// normalizeKey 执行统一归一化：NFKC → 去零宽字符 → 小写 → 去空白与标点。
func normalizeKey(s string) string {
	s = norm.NFKC.String(s)
	s = stripZeroWidth(s)
	s = strings.ToLower(s)
	// Avoid materializing a replacement when the normalized key contains no separators.
	if !normalizeRe.MatchString(s) {
		return s
	}
	return normalizeRe.ReplaceAllString(s, "")
}

// prepareLabel 在识别作者标记或章节序号前清理不可见字符，保留空白的分隔作用。
func prepareLabel(s string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case isZeroWidth(r) || unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, norm.NFKC.String(s))
	return strings.TrimSpace(clean)
}

func labelKey(s string) string {
	key := strings.Map(func(r rune) rune {
		if isSeparator(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
	// 删除分隔字符后，相邻字符可能形成新的规范等价序列。
	return norm.NFC.String(key)
}

// stripZeroWidth 移除零宽字符（零宽空格、连接符、方向标记、BOM 等）。
func stripZeroWidth(s string) string {
	return strings.Map(func(r rune) rune {
		if isZeroWidth(r) {
			return -1
		}
		return r
	}, s)
}

func isZeroWidth(r rune) bool {
	switch r {
	case 0x200B, 0x200C, 0x200D, 0x200E, 0x200F, // ZWSP / ZWNJ / ZWJ / LRM / RLM
		0x202A, 0x202B, 0x202C, 0x202D, 0x202E, // 双向嵌入/覆盖
		0x2060, // WORD JOINER
		0xFEFF, // ZERO WIDTH NO-BREAK SPACE / BOM
		0x00AD, // SOFT HYPHEN
		0x180E: // MONGOLIAN VOWEL SEPARATOR
		return true
	}
	return false
}

// findFirstNumber 从字符串开头扫描，返回第一个章节号（阿拉伯或中文数字）的
// 数值与其结束位置（rune 下标）。无数字返回 ok=false。
//
// 中文数字（一 ~ 九千九百九十九）只有在合法章节序号上下文中才提取为章节号，
// 避免「一念永恒」「九州风云」「十字路口」「百年孤独」等普通词语被误识别。
func findFirstNumber(runes []rune) (num int, end int, ok bool) {
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if isArabicDigit(r) {
			j := i
			for j < len(runes) && isArabicDigit(runes[j]) && j-i < 6 {
				j++
			}
			v, err := strconv.Atoi(string(runes[i:j]))
			if err != nil {
				return 0, 0, false
			}
			return v, j, true
		}
		if isChineseNumeralChar(r) {
			j := i
			for j < len(runes) && isChineseNumeralChar(runes[j]) {
				j++
			}
			if v, ok2 := parseChineseNumeral(string(runes[i:j])); ok2 && isChapterNumeralContext(runes, i, j) {
				return v, j, true
			}
			// 含「万/亿」等超出上限，或非合法章节序号上下文：跳过该中文数字串。
			i = j - 1
		}
	}
	return 0, 0, false
}

// isChapterNumeralContext 判断中文数字串是否处于合法的章节序号上下文：
//
//	① 前紧邻「第/卷」序号前缀（如 第一百零八回、第一千章）；
//	② 后紧邻章节量词（章/节/回/话/卷/篇/集）或标点/空白分隔符（如 一百零八 风起、
//	   一、初入、十二章）；
//	③ 整个标题（去前后空白/标点）本身就是纯中文数字（如 第一百零八、十二）。
func isChapterNumeralContext(runes []rune, i, j int) bool {
	if i > 0 && (runes[i-1] == '第' || runes[i-1] == '卷') {
		return true
	}
	if j < len(runes) && (isChapterUnit(runes[j]) || isSeparator(runes[j])) {
		return true
	}
	return isPureNumeralTitle(runes, i, j)
}

// isChapterUnit 判断字符是否为章节量词。
func isChapterUnit(r rune) bool {
	switch r {
	case '章', '节', '回', '话', '卷', '篇', '集':
		return true
	}
	return false
}

// isSeparator 同时用于章节号边界及作者与章节键的清理。
// ASCII 符号沿用旧键的 POSIX punct 范围，「～」涵盖尚未做 NFKC 的分隔符。
func isSeparator(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r) || (r <= unicode.MaxASCII && unicode.IsSymbol(r)) || r == '～'
}

// isPureNumeralTitle 判断数字串两侧是否只有空白/标点，即标题本身就是纯中文数字。
func isPureNumeralTitle(runes []rune, i, j int) bool {
	for k := 0; k < i; k++ {
		if !isSeparator(runes[k]) {
			return false
		}
	}
	for k := j; k < len(runes); k++ {
		if !isSeparator(runes[k]) {
			return false
		}
	}
	return true
}

// cleanChapterTitle 去掉章节号后的可选章节标记，再归一化剩余文本。
func cleanChapterTitle(runes []rune, numEnd int) string {
	// Match Go regexp's POSIX space class [\t\n\v\f\r ] before at most one unit.
	for numEnd < len(runes) {
		switch runes[numEnd] {
		case '\t', '\n', '\v', '\f', '\r', ' ':
			numEnd++
			continue
		}
		break
	}
	if numEnd < len(runes) && isChapterUnit(runes[numEnd]) {
		numEnd++
	}
	return labelKey(string(runes[numEnd:]))
}

func isArabicDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func isChineseNumeralChar(r rune) bool {
	if _, ok := cnDigit[r]; ok {
		return true
	}
	if _, ok := cnUnit[r]; ok {
		return true
	}
	if cnLargeUnit[r] {
		return true
	}
	return false
}

// parseChineseNumeral 解析按位或带十/百/千单位的中文数字（0..9999）。
func parseChineseNumeral(s string) (int, bool) {
	const limit = 9999
	if s == "" {
		return 0, false
	}
	total, number, digits := 0, 0, 0
	lastUnit := limit + 1
	for _, r := range s {
		if d, ok := cnDigit[r]; ok {
			number = number*10 + d
			if number > limit {
				return 0, false
			}
			digits++
			continue
		}
		unit, ok := cnUnit[r]
		if !ok || unit >= lastUnit || number > 9 || (digits > 0 && number == 0) {
			return 0, false
		}
		total += max(number, 1) * unit
		lastUnit = unit
		number, digits = 0, 0
	}
	if lastUnit <= limit && number > 9 {
		return 0, false
	}
	// 百、千后的单个非零数字表示下一位，显式零占位时仍按个位计算。
	if lastUnit <= 1000 && lastUnit >= 100 && digits == 1 {
		number *= lastUnit / 10
	}
	return total + number, true
}
