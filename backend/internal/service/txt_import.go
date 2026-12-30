package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"yreader/backend/internal/repository"
)

// TXT 分章正则：允许行首缩进（含全角空格）。
const (
	txtLead = `[\s\p{Zs}\x{FEFF}]*(?:#{1,6}[ \t\p{Zs}]+)?`
	txtNum  = `[零〇一二两兩三四五六七八九十百千万\d０-９]+`
	// Chapter and section headings accept fullwidth digits without rewriting the title.
	txtChapterNum = `[零〇一二两兩三四五六七八九十百千万萬\d０-９]+`
	// Keep the legacy I/V/X forms and require standard spelling for 40–3999.
	txtLargeRoman = `(?i:(?:(?:m{1,3}(?:cm|cd|d?c{0,3})|cm|cd|dc{0,3}|c{1,3})(?:xc|xl|l?x{0,3})|xc|xl|lx{0,3})(?:ix|iv|v?i{0,3}))`
)

var (
	// A separated 回 is a chapter marker, but prose such as 第一回合 is not.
	reZhChapter = regexp.MustCompile(`(?m)^` + txtLead + `第[ \t\p{Zs}]*` + txtChapterNum + `[ \t\p{Zs}]*(?:章[^\n]*|回(?:[ \t\p{Zs}\p{P}][^\n]*)?)$`)
	reZhSection = regexp.MustCompile(`(?m)^` + txtLead + `第[ \t\p{Zs}]*` + txtChapterNum + `[ \t\p{Zs}]*(?:[节節][^\n]*|[话話](?:[ \t\p{Zs}:：][^\n]*|[・·—][ \t\p{Zs}]*[^ \t\p{Zs}\n][^\n]*)?)$`)
	reVolume    = regexp.MustCompile(`(?m)^` + txtLead + `(?:第[ \t\p{Zs}]*` + txtNum + `[ \t\p{Zs}]*卷|卷[ \t\p{Zs}]*[零〇一二两兩三四五六七八九十百千\d０-９]+)[^\n]*$`)
	reEnChapter = regexp.MustCompile(`(?m)^` + txtLead + `(?i:Chapter|Chap\.?)[ \t\p{Zs}]+(?:[\d０-９][^\n]*|(?:[IVXivx]+|[Ⅰ-Ⅻⅰ-ⅻ]|` + txtLargeRoman + `)(?:[^\p{L}\p{N}\p{M}\n][^\n]*)?)$`)
	reNumTitle  = regexp.MustCompile(`(?m)^[ \t\p{Zs}]*[0-9０-９]+(?:[.．、][ \t\p{Zs}]*|[ \t\p{Zs}]+)[^ \t\p{Zs}\r\n][^\r\n]{0,29}\r?$`)
)

// txtSingleChapterMaxRunes 单章切块阈值；txtMaxFileBytes 与 txtMaxChapters 防止大文件/海量章节 OOM。
const (
	txtSingleChapterMaxRunes = 50000
	txtMaxFileBytes          = 64 << 20
	txtMaxChapters           = 20000
)

// decodeTXT 按 BOM → UTF-16 → UTF-8 → GBK → Big5 → GB18030 → ISO-8859-1 顺序解码。
func decodeTXT(raw []byte) (string, error) {
	return decodeTXTContext(context.Background(), raw)
}

func decodeTXTContext(ctx context.Context, raw []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		if !utf8.Valid(raw[3:]) {
			return "", fmt.Errorf("%w: invalid UTF-8 after BOM", repository.ErrInvalidArgument)
		}
		return string(raw[3:]), nil
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return decodeUTF16(raw[2:], binary.LittleEndian)
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		return decodeUTF16(raw[2:], binary.BigEndian)
	}

	// 直接对整个缓冲区做 UTF-8 判定：按字节切片抽样可能截断多字节序列，
	// 导致合法 UTF-8 被误判并降级成 GBK（3000 章样本曾因此只切出 4 块）。
	if utf8.Valid(raw) {
		return string(raw), nil
	}
	// GBK 与 Big5 的字节区间存在重叠：同一段字节往往能被两者「成功」解码，
	// 但只有其中一种还原出真实文字。这里按「分章标题命中数」打分择优，
	// 平票时保持规范顺序（GBK 优先）。
	gbkText, gbkOK := decodeIfValid(raw, simplifiedchinese.GBK)
	big5Text, big5OK := decodeIfValid(raw, traditionalchinese.Big5)
	switch {
	case gbkOK && big5OK:
		big5Score, err := chapterScore(ctx, big5Text)
		if err != nil {
			return "", err
		}
		gbkScore, err := chapterScore(ctx, gbkText)
		if err != nil {
			return "", err
		}
		if big5Score > gbkScore {
			return big5Text, nil
		}
		return gbkText, nil
	case gbkOK:
		return gbkText, nil
	case big5OK:
		return big5Text, nil
	}
	if text, ok := decodeIfValid(raw, simplifiedchinese.GB18030); ok {
		return text, nil
	}
	out, err := charmap.ISO8859_1.NewDecoder().Bytes(raw)
	return string(out), err
}

// decodeIfValid 校验解码结果。GB18030 中可以直接编码 U+FFFD，必须与解码替代符区分。
func decodeIfValid(raw []byte, enc encoding.Encoding) (string, bool) {
	out, err := enc.NewDecoder().Bytes(raw)
	if err != nil || !utf8.Valid(out) {
		return "", false
	}
	if bytes.ContainsRune(out, utf8.RuneError) {
		if enc != simplifiedchinese.GB18030 {
			return "", false
		}
		roundTrip, err := enc.NewEncoder().Bytes(out)
		if err != nil || !bytes.Equal(roundTrip, raw) {
			return "", false
		}
	}
	return string(out), true
}

// chapterScore 统计文本中分章标题的命中数，用于在 GBK/Big5 之间择优。
func chapterScore(ctx context.Context, s string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s = normalizeTXTLineEndings(normalizeTXTPageBreaks(s))
	const capScore = txtMaxChapters + 1
	score := 0
	for _, re := range []*regexp.Regexp{reZhChapter, reZhSection, reVolume} {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		score += len(re.FindAllStringIndex(s, capScore-score))
		if score == capScore {
			break
		}
	}
	return score, ctx.Err()
}

func decodeUTF16(b []byte, order binary.ByteOrder) (string, error) {
	if len(b)%2 != 0 {
		return "", fmt.Errorf("%w: incomplete UTF-16 code unit", repository.ErrInvalidArgument)
	}
	var text strings.Builder
	for i := 0; i < len(b); i += 2 {
		r := rune(order.Uint16(b[i:]))
		if utf16.IsSurrogate(r) {
			if i+2 < len(b) {
				r = utf16.DecodeRune(r, rune(order.Uint16(b[i+2:])))
			} else {
				r = utf8.RuneError
			}
			if r == utf8.RuneError {
				return "", fmt.Errorf("%w: unpaired UTF-16 surrogate", repository.ErrInvalidArgument)
			}
			i += 2
		}
		text.WriteRune(r)
	}
	return text.String(), nil
}

// Unicode line and paragraph separators occur in copied and exported TXT.
// Normalize before scoring headings as well as before splitting the text.
var txtLineEndings = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n\n")

func normalizeTXTLineEndings(s string) string {
	return txtLineEndings.Replace(s)
}

// Form feeds are permitted by TXT validation and mark physical page breaks.
// Project them before identifying headings, without changing EPUB normalization.
func normalizeTXTPageBreaks(s string) string {
	return strings.ReplaceAll(s, "\f", "\n\n")
}

// normalizeText 统一换行并压缩多余空行。
func normalizeText(s string) string {
	return normalizeImportedText(s, false)
}

func normalizeImportedText(s string, collapseLayoutSpace bool) string {
	var out strings.Builder
	start, pending := 0, 0
	// Only line endings and trailing layout whitespace change. Delay writing
	// newlines until the next nonempty line, capping the entire run at two.
	writeLine := func(end int) {
		line := strings.TrimRight(s[start:end], " \t\u3000")
		if line == "" || collapseLayoutSpace && strings.TrimSpace(line) == "" {
			return
		}
		if out.Cap() == 0 {
			out.Grow(len(s))
		}
		if pending >= 1 {
			out.WriteByte('\n')
		}
		if pending == 2 {
			out.WriteByte('\n')
		}
		out.WriteString(line)
		pending = 0
	}
	for i := 0; i < len(s); {
		newlines, width := 0, 1
		switch s[i] {
		case '\r':
			newlines = 1
			if i+1 < len(s) && s[i+1] == '\n' {
				width = 2
			}
		case '\n':
			newlines = 1
		case 0xe2:
			if i+2 < len(s) && s[i+1] == 0x80 {
				switch s[i+2] {
				case 0xa8:
					newlines, width = 1, 3
				case 0xa9:
					newlines, width = 2, 3
				}
			}
		}
		if newlines > 0 {
			writeLine(i)
			pending = min(2, pending+newlines)
			start = i + width
		}
		i += width
	}
	// A one-line text needs no builder or reallocation at all.
	if start == 0 {
		return strings.TrimSpace(s)
	}
	writeLine(len(s))
	return strings.TrimSpace(out.String())
}

// Advance byte offsets on rune boundaries without allocating a whole []rune.
func txtChunkEnd(s string, start int) int {
	end := start
	for n := 0; n < txtSingleChapterMaxRunes && end < len(s); n++ {
		_, size := utf8.DecodeRuneInString(s[end:])
		end += size
	}
	return end
}

// Decoded uploads are valid UTF-8; retain the old []rune conversion behavior
// for direct parseTXTRaw callers supplying invalid bytes.
func txtRuneContent(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.Map(func(r rune) rune { return r }, s)
}

type txtSplitPattern struct {
	name string
	re   *regexp.Regexp
}

// parseTXTRaw 把已解码的纯文本切成章节。
func parseTXTRaw(ctx context.Context, text, bookTitle string) (*parsedBook, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var warnings []string
	pb := &parsedBook{Title: bookTitle}

	// 先统一换行，让各类输入使用同一套行首/行尾规则。
	text = normalizeTXTLineEndings(normalizeTXTPageBreaks(text))

	// 投票顺序即平票优先级：中文章节 > 卷章结构 > 中文小节 > 英文章节 > 数字标题。
	patterns := []txtSplitPattern{
		{"中文章节", reZhChapter},
		{"卷章结构", reVolume},
		{"中文小节", reZhSection},
		{"英文章节", reEnChapter},
		{"数字标题", reNumTitle},
	}
	bestIdx, bestCount := -1, 0
	var bestLocs [][]int
	for i, p := range patterns {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if p.re == reNumTitle && bestCount > 1 && (patterns[bestIdx].re == reZhChapter || patterns[bestIdx].re == reVolume || patterns[bestIdx].re == reZhSection || patterns[bestIdx].re == reEnChapter) {
			// 数字标题仅作回退，避免正文编号盖过明确的分章。
			continue
		}
		// Stop once the chapter limit is exceeded so short-line inputs cannot allocate unbounded match slices.
		locs := p.re.FindAllStringIndex(text, txtMaxChapters+1)
		if n := len(locs); n > bestCount {
			bestIdx, bestCount, bestLocs = i, n, locs
		}
	}

	if bestIdx < 0 || bestCount <= 1 {
		normalized := normalizeText(text)
		if utf8.RuneCountInString(normalized) <= txtSingleChapterMaxRunes {
			warnings = append(warnings, "未识别到章节标题，整本作为单章")
			title := strings.TrimSpace(bookTitle)
			if title == "" {
				title = "正文"
			}
			pb.Chapters = []parsedChapter{{Title: title, Content: txtRuneContent(normalized)}}
			return pb, warnings, nil
		}
		warnings = append(warnings, fmt.Sprintf("未识别到章节标题，按 %d 字符切块", txtSingleChapterMaxRunes))
		for i := 0; i < len(normalized); {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if len(pb.Chapters) >= txtMaxChapters {
				return nil, nil, fmt.Errorf("%w: txt chapter count exceeds %d limit", repository.ErrInvalidArgument, txtMaxChapters)
			}
			end := txtChunkEnd(normalized, i)
			pb.Chapters = append(pb.Chapters, parsedChapter{
				Title:   fmt.Sprintf("第 %d 部分", len(pb.Chapters)+1),
				Content: txtRuneContent(normalized[i:end]),
			})
			i = end
		}
		return pb, warnings, nil
	}

	re := patterns[bestIdx].re
	locs := bestLocs
	if len(locs) > txtMaxChapters {
		return nil, nil, fmt.Errorf("%w: txt chapter count %d exceeds %d limit", repository.ErrInvalidArgument, len(locs), txtMaxChapters)
	}

	splitWarned := false
	appendChapter := func(title, content string, isVol bool) error {
		if utf8.RuneCountInString(content) <= txtSingleChapterMaxRunes {
			if len(pb.Chapters) >= txtMaxChapters {
				return fmt.Errorf("%w: txt chapter count exceeds %d limit", repository.ErrInvalidArgument, txtMaxChapters)
			}
			pb.Chapters = append(pb.Chapters, parsedChapter{
				Title:    title,
				IsVolume: isVol,
				Content:  content,
			})
			return nil
		}
		if !splitWarned {
			warnings = append(warnings, fmt.Sprintf("部分超长章节超过 %d 字符，已自动分段", txtSingleChapterMaxRunes))
			splitWarned = true
		}
		for part, pos := 1, 0; pos < len(content); part++ {
			if len(pb.Chapters) >= txtMaxChapters {
				return fmt.Errorf("%w: txt chapter count exceeds %d limit", repository.ErrInvalidArgument, txtMaxChapters)
			}
			chunkEnd := txtChunkEnd(content, pos)
			chunkTitle := title
			if part > 1 {
				chunkTitle = fmt.Sprintf("%s (%d)", title, part)
			}
			pb.Chapters = append(pb.Chapters, parsedChapter{
				Title:    chunkTitle,
				IsVolume: isVol && part == 1,
				Content:  txtRuneContent(content[pos:chunkEnd]),
			})
			pos = chunkEnd
		}
		return nil
	}
	if preface := txtPreface(text[:locs[0][0]]); preface != "" {
		// The reader already renders the preface chapter's title separately.
		// Only discard a duplicate standalone heading, never preface prose.
		if title, body, ok := strings.Cut(preface, "\n"); ok && title == "序章" && strings.TrimSpace(body) != "" {
			preface = strings.TrimLeft(body, "\n")
		}
		if err := appendChapter("序章", preface, false); err != nil {
			return nil, nil, err
		}
	}
	for i, loc := range locs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// A concatenated TXT may leave a file marker at the next heading.
		title := strings.TrimSpace(strings.TrimLeftFunc(text[loc[0]:loc[1]], func(r rune) bool {
			return r == '\uFEFF' || unicode.IsSpace(r)
		}))
		if remainder := strings.TrimLeft(title, "#"); len(title)-len(remainder) >= 1 && len(title)-len(remainder) <= 6 {
			// The strong heading expressions admit Markdown structural markers
			// only when a horizontally separated chapter label follows.
			if stripped := strings.TrimLeftFunc(remainder, func(r rune) bool { return r == '\t' || unicode.Is(unicode.Zs, r) }); stripped != remainder {
				title = stripped
			}
		}
		start := loc[1]
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		content := normalizeText(text[start:end])
		if err := appendChapter(title, content, re == reVolume && content == ""); err != nil {
			return nil, nil, err
		}
	}
	return pb, warnings, nil
}

// txtPreface 跳过开头连续的书名、作者和简介标签，保留后续实际正文。
func txtPreface(prefix string) string {
	prefix = normalizeText(prefix)
	for prefix != "" {
		line, rest, _ := strings.Cut(prefix, "\n")
		label, _, found := strings.Cut(strings.Replace(line, "：", ":", 1), ":")
		if !found {
			break
		}
		switch strings.TrimSpace(label) {
		case "书名", "書名", "作者", "简介", "簡介":
			prefix = strings.TrimSpace(rest)
		default:
			return prefix
		}
	}
	return prefix
}

// parseTXT 解码并分章。
func (s *ImportService) parseTXT(ctx context.Context, file *os.File, size int64, bookTitle string) (*parsedBook, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if size > txtMaxFileBytes {
		return nil, nil, fmt.Errorf("%w: txt file exceeds %d bytes limit", repository.ErrInvalidArgument, txtMaxFileBytes)
	}
	readLimit := size
	if readLimit < 0 || readLimit > txtMaxFileBytes {
		readLimit = txtMaxFileBytes
	}
	raw, err := io.ReadAll(io.LimitReader(file, readLimit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read txt: %w", err)
	}
	if int64(len(raw)) > txtMaxFileBytes {
		return nil, nil, fmt.Errorf("%w: txt file exceeds %d bytes limit", repository.ErrInvalidArgument, txtMaxFileBytes)
	}
	if len(raw) == 0 {
		return nil, nil, fmt.Errorf("%w: empty file", repository.ErrInvalidArgument)
	}
	text, err := decodeTXTContext(ctx, raw)
	if err != nil {
		return nil, nil, err
	}
	text = strings.ReplaceAll(text, "\x00", "")
	if strings.TrimSpace(text) == "" || strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && !strings.ContainsRune("\t\r\n\f\v", r)
	}) >= 0 {
		return nil, nil, fmt.Errorf("%w: TXT is empty or contains binary control characters", repository.ErrInvalidArgument)
	}
	parsed, warnings, err := parseTXTRaw(ctx, text, bookTitle)
	if err != nil {
		return nil, nil, err
	}
	for _, chapter := range parsed.Chapters {
		if !chapter.IsVolume && strings.TrimSpace(chapter.Content) != "" {
			return parsed, warnings, nil
		}
	}
	return nil, nil, fmt.Errorf("%w: TXT contains no readable chapter body", repository.ErrInvalidArgument)
}
