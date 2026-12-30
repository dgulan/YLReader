package service

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"golang.org/x/net/html"

	"yreader/backend/internal/repository"
)

const (
	epubMaxEntryBytes         = 8 << 20   // 单条目解压上限 8 MiB
	epubMaxTotalBytes         = 128 << 20 // 整本解压累计上限 128 MiB
	epubMaxChapterOutputBytes = 128 << 20 // 非卷名章节正文累计输出上限 128 MiB
	epubMaxTOCEntries         = 5000      // 最大目录条目数
)

var errEPUBEntryNotFound = errors.New("epub entry not found")

var epubXMLCharset = regexp.MustCompile(`encoding[ \t\r\n]*=[ \t\r\n]*['\"]([^'\"]+)['\"]`)

// unmarshalEPUBXML recognizes an explicit UTF-16 byte-order mark in ordinary
// EPUB metadata and navigation XML. It does not change XHTML or DRM parsing.
func unmarshalEPUBXML(data []byte, dest any) error {
	var order binary.ByteOrder
	declaredOrder := ""
	if len(data) >= 2 {
		switch {
		case data[0] == 0xFF && data[1] == 0xFE:
			order, declaredOrder = binary.LittleEndian, "utf-16le"
		case data[0] == 0xFE && data[1] == 0xFF:
			order, declaredOrder = binary.BigEndian, "utf-16be"
		}
	}
	if order == nil {
		return xml.Unmarshal(data, dest)
	}
	value, err := decodeUTF16(data[2:], order)
	if err != nil {
		return err
	}
	if strings.HasPrefix(value, "<?xml") && len(value) > 5 && strings.ContainsRune(" \t\r\n", rune(value[5])) {
		declaration, _, _ := strings.Cut(value, "?>")
		if match := epubXMLCharset.FindStringSubmatch(declaration); len(match) != 0 {
			label := strings.ToLower(match[1])
			if label != "utf-16" && label != declaredOrder {
				return fmt.Errorf("epub XML encoding does not match UTF-16 byte order")
			}
		}
	}
	decoder := xml.NewDecoder(strings.NewReader(value))
	decoder.CharsetReader = func(label string, reader io.Reader) (io.Reader, error) {
		label = strings.ToLower(label)
		if label == "utf-16" || label == declaredOrder {
			return reader, nil // The BOM-directed conversion above already decoded the stream.
		}
		return nil, fmt.Errorf("unsupported EPUB XML encoding after UTF-16 conversion")
	}
	return decoder.Decode(dest)
}

type epubReadBudget struct {
	remaining int64
}

// ---- EPUB 元数据容器 ----

type epubContainer struct {
	Rootfiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

type epubManifestItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr"`
}

type epubPackage struct {
	Metadata struct {
		Titles []struct {
			ID    string `xml:"id,attr"`
			Value string `xml:",chardata"`
		} `xml:"title"`
		Creator []struct {
			ID    string `xml:"id,attr"`
			Role  string `xml:"http://www.idpf.org/2007/opf role,attr"`
			Value string `xml:",chardata"`
		} `xml:"creator"`
		Meta []struct {
			Name     string `xml:"name,attr"`
			Content  string `xml:"content,attr"`
			Property string `xml:"property,attr"`
			Scheme   string `xml:"scheme,attr"`
			Refines  string `xml:"refines,attr"`
			Value    string `xml:",chardata"`
		} `xml:"meta"`
	} `xml:"metadata"`
	Manifest struct {
		Items []epubManifestItem `xml:"item"`
	} `xml:"manifest"`
	Spine struct {
		TOC      string `xml:"toc,attr"`
		ItemRefs []struct {
			IDRef  string `xml:"idref,attr"`
			Linear string `xml:"linear,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

type ncxPoint struct {
	Label   string `xml:"navLabel>text"`
	Content struct {
		Src string `xml:"src,attr"`
	} `xml:"content"`
	Points []ncxPoint `xml:"navPoint"`
}

type epubNCX struct {
	NavMap struct {
		Points []ncxPoint `xml:"navPoint"`
	} `xml:"navMap"`
}

// tocEntry 是打平后的目录项。
type tocEntry struct {
	Title      string
	Href       string
	HasChild   bool
	SubtreeEnd int
}

// Fold a ZIP name using the same Unicode simple-fold equivalence as
// strings.EqualFold. Preserve the first archive entry for case collisions.
func epubFold(s string) string {
	return strings.Map(func(r rune) rune {
		m := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < m {
				m = next
			}
		}
		return m
	}, s)
}

type epubZipIndex struct{ exact, folded map[string]*zip.File }

func indexEPUBZip(ctx context.Context, zr *zip.Reader) (*epubZipIndex, error) {
	z := &epubZipIndex{make(map[string]*zip.File, len(zr.File)), make(map[string]*zip.File, len(zr.File))}
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := z.exact[f.Name]; !ok {
			z.exact[f.Name] = f
		}
		k := epubFold(f.Name)
		if _, ok := z.folded[k]; !ok {
			z.folded[k] = f
		}
	}
	return z, nil
}

// Honor the resolved exact name before the legacy case-insensitive and
// percent-unescaped fallback. Keep all bounded decompression checks.
func readZipByName(ctx context.Context, z *epubZipIndex, name string, budget *epubReadBudget) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := findEPUBZipEntry(z, name)
	if f == nil {
		return nil, fmt.Errorf("%w: %q", errEPUBEntryNotFound, name)
	}
	return readZipFileBounded(ctx, f, budget)
}

func findEPUBZipEntry(z *epubZipIndex, name string) *zip.File {
	if f := z.exact[name]; f != nil {
		return f
	}
	candidates := []string{name, strings.ToLower(name)}
	if unesc, err := url.PathUnescape(name); err == nil {
		candidates = append(candidates, unesc, strings.ToLower(unesc))
	}
	for _, c := range candidates {
		if f := z.folded[epubFold(c)]; f != nil {
			return f
		}
	}
	return nil
}

var errEPUBCoverTooLarge = errors.New("epub cover exceeds size limit")

// An oversized cover is optional, but validate its ZIP stream, CRC, context,
// and cumulative decompression budget before skipping. Discard in bounded
// chunks rather than allocating its content. Other entry limits are unchanged.
func readEPUBCover(ctx context.Context, z *epubZipIndex, name string, budget *epubReadBudget) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := findEPUBZipEntry(z, name)
	if f == nil {
		return nil, fmt.Errorf("%w: %q", errEPUBEntryNotFound, name)
	}
	if f.UncompressedSize64 <= maxImportCoverBytes {
		return readZipFileBounded(ctx, f, budget)
	}
	if budget == nil || budget.remaining < 0 || f.UncompressedSize64 > uint64(budget.remaining) {
		return nil, fmt.Errorf("%w: epub total uncompressed size exceeds %d bytes limit", repository.ErrInvalidArgument, epubMaxTotalBytes)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, classifyEPUBReadError(err)
	}
	defer rc.Close()
	var chunk [32 << 10]byte
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := rc.Read(chunk[:])
		if int64(n) > budget.remaining {
			return nil, fmt.Errorf("%w: epub total uncompressed size exceeds %d bytes limit", repository.ErrInvalidArgument, epubMaxTotalBytes)
		}
		budget.remaining -= int64(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, classifyEPUBReadError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errEPUBCoverTooLarge
}

func readZipFileBounded(ctx context.Context, f *zip.File, budget *epubReadBudget) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rc, err := f.Open()
	if err != nil {
		return nil, classifyEPUBReadError(err)
	}
	defer rc.Close()

	limit := int64(epubMaxEntryBytes)
	if budget != nil && budget.remaining < limit {
		limit = budget.remaining
	}
	if limit < 0 {
		limit = 0
	}
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, classifyEPUBReadError(err)
	}
	if int64(len(data)) > int64(epubMaxEntryBytes) {
		return nil, fmt.Errorf("%w: epub entry %q exceeds %d bytes limit", repository.ErrInvalidArgument, f.Name, epubMaxEntryBytes)
	}
	if budget != nil {
		if int64(len(data)) > budget.remaining {
			return nil, fmt.Errorf("%w: epub total uncompressed size exceeds %d bytes limit", repository.ErrInvalidArgument, epubMaxTotalBytes)
		}
		budget.remaining -= int64(len(data))
	}
	return data, nil
}

// classifyEPUBReadError 保留取消和真实 I/O 错误，只将无法读取的 EPUB 格式归作无效输入。
func classifyEPUBReadError(err error) error {
	var corruptDeflate flate.CorruptInputError
	if errors.Is(err, errEPUBEntryNotFound) || errors.Is(err, zip.ErrFormat) ||
		errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, zip.ErrChecksum) ||
		errors.Is(err, zip.ErrInsecurePath) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &corruptDeflate) {
		return fmt.Errorf("%w: %w", repository.ErrInvalidArgument, err)
	}
	return err
}

// resolveHref 把 OPF/NCX 内相对路径解析为 zip 内绝对路径。
func resolveHref(baseDir, href string) string {
	// Strip URI delimiters before unescaping literal %3F or %23 in a member name.
	if i := strings.IndexAny(href, "?#"); i >= 0 {
		href = href[:i]
	}
	return resolveEPUBPath(baseDir, href)
}

func resolveEPUBPath(baseDir, href string) string {
	if href == "" {
		return ""
	}
	if decoded, err := url.PathUnescape(href); err == nil {
		href = decoded
	}
	if strings.HasPrefix(href, "/") {
		return strings.TrimPrefix(path.Clean(href), "/")
	}
	return path.Clean(path.Join(baseDir, href))
}

// checkEPUBDRM 仅拦截真实内容加密；字体混淆放行。
// epubEncryption 只解析判定 DRM 所需的最小结构。
type epubEncryption struct {
	EncryptedData []struct {
		EncryptionMethod struct {
			Algorithm string `xml:"Algorithm,attr"`
		} `xml:"EncryptionMethod"`
		CipherData struct {
			CipherReference struct {
				URI string `xml:"URI,attr"`
			} `xml:"CipherReference"`
		} `xml:"CipherData"`
	} `xml:"EncryptedData"`
}

// checkEPUBDRM 依据 META-INF/encryption.xml 判定内容是否受 DRM 保护：
// 正文/章节资源被加密即为 DRM；仅字体混淆（.ttf/.otf/.woff）属于合法用途，放行。
func checkEPUBDRM(ctx context.Context, zr *epubZipIndex, budget *epubReadBudget) error {
	raw, err := readZipByName(ctx, zr, "META-INF/encryption.xml", budget)
	if err != nil {
		if errors.Is(err, errEPUBEntryNotFound) {
			return nil // 没有加密清单即未加密
		}
		return err
	}
	lower := strings.ToLower(string(raw))
	for _, algo := range []string{"adept", "lcp", "marvin"} {
		if strings.Contains(lower, algo) {
			return ErrDRMProtected
		}
	}
	var enc epubEncryption
	if err := xml.Unmarshal(raw, &enc); err != nil {
		return ErrDRMProtected
	}
	for _, ed := range enc.EncryptedData {
		uri := strings.ToLower(strings.TrimSpace(ed.CipherData.CipherReference.URI))
		switch {
		case strings.HasSuffix(uri, ".ttf"), strings.HasSuffix(uri, ".otf"),
			strings.HasSuffix(uri, ".woff"), strings.HasSuffix(uri, ".woff2"):
			continue // 字体混淆：允许
		default:
			return ErrDRMProtected
		}
	}
	return nil
}

var epubMetaCharset = regexp.MustCompile(`(?i)charset[ \t]*=[ \t]*["']?([a-z0-9._-]+)`)

// XML declaration or actual HTML meta tag in the bounded leading document.
func declaredEPUBHTMLCharset(data []byte) string {
	head := data[:min(len(data), 4096)]
	if bytes.HasPrefix(head, []byte("<?xml")) {
		declaration, _, _ := strings.Cut(string(head), "?>")
		if m := epubXMLCharset.FindStringSubmatch(declaration); len(m) > 0 {
			return strings.ToLower(strings.TrimSpace(m[1]))
		}
	}
	z := html.NewTokenizer(bytes.NewReader(head))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken, html.SelfClosingTagToken:
			tok := z.Token()
			if tok.Data != "meta" {
				continue
			}
			content, httpEquiv := "", ""
			for _, a := range tok.Attr {
				switch a.Key {
				case "charset":
					return strings.ToLower(strings.TrimSpace(a.Val))
				case "content":
					content = a.Val
				case "http-equiv":
					httpEquiv = a.Val
				}
			}
			if strings.EqualFold(strings.TrimSpace(httpEquiv), "content-type") {
				if m := epubMetaCharset.FindStringSubmatch(content); len(m) > 0 {
					return strings.ToLower(m[1])
				}
			}
		}
	}
}

func decodeEPUBHTML(data []byte) ([]byte, error) {
	bad := func() ([]byte, error) {
		return nil, fmt.Errorf("%w: invalid EPUB HTML encoding", repository.ErrInvalidArgument)
	}
	if len(data) > epubMaxEntryBytes {
		return bad()
	}
	var text string
	var err error
	switch {
	case bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		if !utf8.Valid(data[3:]) {
			return bad()
		}
		text = string(data[3:])
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		text, err = decodeUTF16(data[2:], binary.LittleEndian)
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		text, err = decodeUTF16(data[2:], binary.BigEndian)
	case utf8.Valid(data):
		text = string(data)
	default:
		label := declaredEPUBHTMLCharset(data)
		var enc encoding.Encoding
		switch label {
		case "gbk", "gb2312":
			enc = simplifiedchinese.GBK
		case "gb18030":
			enc = simplifiedchinese.GB18030
		case "big5":
			enc = traditionalchinese.Big5
		case "iso-8859-1":
			enc = charmap.ISO8859_1
		case "windows-1252":
			enc = charmap.Windows1252
		case "":
			text, err = decodeTXT(data)
		default:
			return bad()
		}
		if enc != nil {
			var ok bool
			text, ok = decodeIfValid(data, enc)
			if !ok {
				return bad()
			}
		}
	}
	if err != nil || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return bad()
	}
	return []byte(text), nil
}

// extractEPUBText 把 XHTML 正文按块级元素切分成纯文本。
func extractEPUBText(data []byte) (string, string, error) {
	text, title, _, err := extractEPUBTextSegments(data, nil)
	return text, title, err
}

// Segment offsets are captured during the ordinary text walk. If a requested
// anchor is absent, ambiguous, skipped by a special renderer, or out of order,
// return the ordinary unsplit text so the caller can conservatively retain it once.
func extractEPUBTextSegments(data []byte, fragments []string) (string, string, []string, error) {
	data, err := decodeEPUBHTML(data)
	if err != nil {
		return "", "", nil, err
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", "", nil, err
	}
	var b strings.Builder
	offsets := make(map[string]int, len(fragments))
	counts := make(map[string]int, len(fragments))
	for _, f := range fragments {
		if f != "" {
			offsets[f] = -1
		}
	}
	record := func(n *html.Node) {
		for _, at := range n.Attr {
			if at.Namespace == "" && (at.Key == "id" || n.Type == html.ElementNode && n.Data == "a" && at.Key == "name") {
				if _, ok := offsets[at.Val]; ok {
					offsets[at.Val] = b.Len()
				}
			}
		}
	}
	if len(fragments) > 1 {
		var count func(*html.Node)
		count = func(n *html.Node) {
			var seen map[string]bool
			for _, at := range n.Attr {
				if at.Namespace == "" && (at.Key == "id" || n.Type == html.ElementNode && n.Data == "a" && at.Key == "name") {
					if _, ok := offsets[at.Val]; ok && !seen[at.Val] {
						counts[at.Val]++
						if seen == nil {
							seen = make(map[string]bool)
						}
						seen[at.Val] = true
					}
				}
			}
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				count(child)
			}
		}
		count(doc)
		walkEPUBTextWithAnchor(doc, &b, record)
	} else {
		walkEPUBText(doc, &b)
	}
	var title string
	if h := firstVisibleEPUBH1(doc); h != nil {
		value := strings.Join(strings.Fields(textOfNode(h)), " ")
		if len(value) <= 2048 {
			title = value
		}
	}
	text := strings.ReplaceAll(normalizeImportedText(b.String(), true), "\x00", "")
	title = strings.ReplaceAll(title, "\x00", "")
	if !utf8.ValidString(text) || !utf8.ValidString(title) {
		return "", "", nil, repository.ErrInvalidArgument
	}
	if len(fragments) > 1 {
		prev := -1
		for i, f := range fragments {
			if f == "" {
				// The first TOC entry for a file commonly omits an anchor
				// while subsequent entries target fragments within that file.
				if i != 0 {
					return text, title, nil, nil
				}
				prev = 0
				continue
			}
			if counts[f] != 1 || offsets[f] <= prev {
				return text, title, nil, nil
			}
			prev = offsets[f]
		}
		parts := make([]string, len(fragments))
		start := 0
		for i := range fragments {
			end := b.Len()
			if i+1 < len(fragments) {
				end = offsets[fragments[i+1]]
			}
			parts[i] = strings.ReplaceAll(normalizeImportedText(b.String()[start:end], true), "\x00", "")
			start = end
		}
		return text, title, parts, nil
	}
	return text, title, nil, nil
}

func epubHasHiddenAttribute(n *html.Node) bool {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return false
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == "hidden" {
			return true
		}
	}
	return false
}

func firstVisibleEPUBH1(n *html.Node) *html.Node {
	if epubHasHiddenAttribute(n) {
		return nil
	}
	if n.Type == html.ElementNode && n.Namespace == "" {
		switch n.Data {
		case "head", "template", "style", "script":
			return nil
		}
		if n.Data == "h1" {
			return n
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if h := firstVisibleEPUBH1(c); h != nil {
			return h
		}
	}
	return nil
}

func walkEPUBText(n *html.Node, b *strings.Builder) { walkEPUBTextWithAnchor(n, b, nil) }

func walkEPUBTextWithAnchor(n *html.Node, b *strings.Builder, anchor func(*html.Node)) {
	if anchor != nil {
		anchor(n)
	}
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
		return
	case html.ElementNode:
		switch n.Data {
		case "script", "style", "head", "title":
			return
		case "template":
			// HTML template contents do not belong to the rendered chapter.
			if n.Namespace == "" {
				return
			}
		case "br":
			b.WriteString("\n")
			return
		case "hr":
			b.WriteString("\n\n")
			return
		case "ol":
			if writeEPUBDecimalList(n, b) {
				return
			}
		case "sup", "sub":
			if writeEPUBNumericScript(n, b) {
				return
			}
		case "q":
			if writeEPUBInlineQuote(n, b) {
				return
			}
		case "ruby":
			if writeEPUBRubyFallback(n, b) {
				return
			}
		case "svg":
			if value := epubSVGDescription(n); value != "" {
				b.WriteString(value)
				return
			}
		case "img":
			// In plain text, retain the author's description without loading the image.
			for _, attr := range n.Attr {
				if attr.Namespace == "" && attr.Key == "alt" {
					b.WriteString(strings.TrimSpace(attr.Val))
					break
				}
			}
			return
		case "th", "td":
			// A compact XHTML row may have no whitespace between cells.
			// Preserve that boundary in the plain-text reading view.
			if n.Parent != nil && n.Parent.Data == "tr" {
				for prev := n.PrevSibling; prev != nil; prev = prev.PrevSibling {
					if prev.Type == html.ElementNode && (prev.Data == "th" || prev.Data == "td") {
						b.WriteByte('\n')
						break
					}
				}
			}
		case "dt", "dd":
			// Compact XHTML does not include separating text between glossary entries.
			defer b.WriteByte('\n')
		case "dl", "p", "div", "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr", "caption",
			"section", "article", "blockquote", "pre", "figure", "figcaption", "aside", "header", "footer", "address", "main", "details", "summary":
			b.WriteString("\n\n")
			defer b.WriteString("\n\n")
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walkEPUBTextWithAnchor(c, b, anchor)
	}
}

// epubSVGDescription uses an authored name only when no SVG text would survive
// ordinary plain-text extraction. Never fetch or render the graphic itself.
func epubSVGDescription(n *html.Node) string {
	if n.Namespace != "svg" || epubSVGHasText(n) {
		return ""
	}
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == "aria-label" {
			if aria := strings.TrimSpace(a.Val); aria != "" {
				return aria
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Namespace == "svg" && c.Data == "title" {
			return strings.TrimSpace(textOfNode(c))
		}
	}
	return ""
}

func epubSVGHasText(n *html.Node) bool {
	if n.Type == html.TextNode {
		return strings.TrimSpace(n.Data) != ""
	}
	if n.Type == html.ElementNode {
		switch n.Data {
		case "title", "style", "script", "head":
			return false
		case "img", "foreignObject":
			return true
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if epubSVGHasText(c) {
			return true
		}
	}
	return false
}

// writeEPUBDecimalList retains semantically meaningful numeric list markers.
func writeEPUBDecimalList(n *html.Node, b *strings.Builder) bool {
	if n.Namespace != "" {
		return false
	}
	isItem := func(c *html.Node) bool {
		return c.Type == html.ElementNode && c.Namespace == "" && c.Data == "li"
	}
	step, next, hasStart := int64(1), int64(1), false
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		switch a.Key {
		case "type":
			if value := strings.TrimSpace(a.Val); value != "" && value != "1" {
				return false
			}
		case "reversed":
			step = -1
		case "start":
			if value, err := strconv.ParseInt(strings.TrimSpace(a.Val), 10, 32); err == nil {
				next, hasStart = value, true
			}
		}
	}
	if step < 0 && !hasStart {
		next = 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if isItem(c) {
				next++
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !isItem(c) {
			walkEPUBText(c, b)
			continue
		}
		for _, a := range c.Attr {
			if a.Namespace == "" && a.Key == "value" {
				if value, err := strconv.ParseInt(strings.TrimSpace(a.Val), 10, 32); err == nil {
					next = value
				}
				break
			}
		}
		b.WriteString("\n\n")
		b.WriteString(strconv.FormatInt(next, 10))
		b.WriteString(". ")
		next += step
		for child := c.FirstChild; child != nil; child = child.NextSibling {
			walkEPUBText(child, b)
		}
		b.WriteString("\n\n")
	}
	return true
}

// writeEPUBNumericScript keeps a plain numeric exponent or index distinct.
func writeEPUBNumericScript(n *html.Node, b *strings.Builder) bool {
	child := n.FirstChild
	if n.Namespace != "" || child == nil || child.Type != html.TextNode || child.NextSibling != nil || child.Data == "" {
		return false
	}
	for i := 0; i < len(child.Data); i++ {
		if child.Data[i] < '0' || child.Data[i] > '9' {
			return false
		}
	}
	digits := [10]rune{'⁰', '¹', '²', '³', '⁴', '⁵', '⁶', '⁷', '⁸', '⁹'}
	if n.Data == "sub" {
		digits = [10]rune{'₀', '₁', '₂', '₃', '₄', '₅', '₆', '₇', '₈', '₉'}
	}
	for i := 0; i < len(child.Data); i++ {
		b.WriteRune(digits[child.Data[i]-'0'])
	}
	return true
}

// Preserve HTML's basic inline quotation meaning in the text-only reader.
// Keep any authored quotation punctuation and leave complex quotations alone.
func writeEPUBInlineQuote(n *html.Node, b *strings.Builder) bool {
	c := n.FirstChild
	if n.Namespace != "" || c == nil || c.NextSibling != nil || c.Type != html.TextNode {
		return false
	}
	text := strings.TrimSpace(c.Data)
	if text == "" {
		return false
	}
	for _, pair := range [][2]string{{"“", "”"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"}, {"「", "」"}, {"『", "』"}, {"«", "»"}, {"„", "“"}} {
		if strings.HasPrefix(text, pair[0]) && strings.HasSuffix(text, pair[1]) {
			return false
		}
	}
	b.WriteRune('“')
	b.WriteString(c.Data)
	b.WriteRune('”')
	return true
}

// writeEPUBRubyFallback keeps base text and reading distinct when the source
// did not supply its own plain-text delimiters.
func writeEPUBRubyFallback(n *html.Node, b *strings.Builder) bool {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "rp" {
			return false
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Namespace == "" && child.Data == "rtc" && writeEPUBRubyContainer(child, b) {
			continue
		}
		if child.Type != html.ElementNode || child.Data != "rt" {
			walkEPUBText(child, b)
			continue
		}
		writeEPUBReading(child, b)
	}
	return true
}

func writeEPUBRubyContainer(n *html.Node, b *strings.Builder) bool {
	hasReading := false
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) == "" || c.Type == html.CommentNode {
			continue
		}
		if c.Type != html.ElementNode || c.Namespace != "" || c.Data != "rt" {
			return false
		}
		hasReading = true
	}
	if !hasReading {
		return false
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			writeEPUBReading(c, b)
		}
	}
	return true
}

func writeEPUBReading(n *html.Node, b *strings.Builder) {
	var reading strings.Builder
	walkEPUBText(n, &reading)
	if label := strings.TrimSpace(reading.String()); label != "" {
		b.WriteByte('(')
		b.WriteString(label)
		b.WriteByte(')')
	}
}

// Line wrapping in EPUB navigation is layout, not part of a chapter title. Keep ordinary
// internal spacing and non-breaking spaces on unwrapped text.
func normalizeEPUBNavLineWrap(label string) string {
	label = strings.TrimSpace(label)
	if !strings.ContainsAny(label, "\r\n") {
		return label
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(strings.ReplaceAll(label, "\r\n", "\n"), "\r", "\n"), "\n") {
		if line = strings.Trim(line, " \t"); line != "" {
			if b.Len() != 0 {
				b.WriteByte(' ')
			}
			b.WriteString(line)
		}
	}
	return b.String()
}

// flattenNCX 先序打平 NCX 目录。
func flattenNCX(ctx context.Context, points []ncxPoint, out *[]tocEntry) error {
	for _, p := range points {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(*out) >= epubMaxTOCEntries {
			return fmt.Errorf("%w: epub toc entries exceed %d limit", repository.ErrInvalidArgument, epubMaxTOCEntries)
		}
		idx := len(*out)
		*out = append(*out, tocEntry{
			Title:    normalizeEPUBNavLineWrap(p.Label),
			Href:     p.Content.Src,
			HasChild: len(p.Points) > 0,
		})
		if err := flattenNCX(ctx, p.Points, out); err != nil {
			return err
		}
		(*out)[idx].SubtreeEnd = len(*out)
	}
	return nil
}

// epubNavTypeAttribute accepts the usual spelling and other prefixes that
// are explicitly bound to the EPUB structure vocabulary on this element.
func epubNavTypeAttribute(element *html.Node, name string) bool {
	if name == "epub:type" {
		return true
	}
	prefix, ok := strings.CutSuffix(name, ":type")
	if !ok || prefix == "" {
		return false
	}
	declared := "xmlns:" + prefix
	for n := element; n != nil; n = n.Parent {
		for _, a := range n.Attr {
			if a.Key == declared {
				return a.Val == "http://www.idpf.org/2007/ops"
			}
		}
	}
	return false
}

// parseEPUBNav 解析 EPUB3 nav 文档中的目录列表。
func parseEPUBNav(ctx context.Context, data []byte) ([]tocEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := decodeEPUBHTML(data)
	if err != nil {
		return nil, err
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, nil
	}
	var entries []tocEntry
	var findNav func(n *html.Node) *html.Node
	findNav = func(n *html.Node) *html.Node {
		if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "template" {
			return nil
		}
		if n.Type == html.ElementNode && n.Data == "nav" {
			for _, a := range n.Attr {
				if !epubNavTypeAttribute(n, a.Key) {
					continue
				}
				for term := range strings.FieldsSeq(a.Val) {
					if term == "toc" {
						return n
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if found := findNav(c); found != nil {
				return found
			}
		}
		return nil
	}
	nav := findNav(doc)
	if nav == nil {
		return nil, nil
	}
	var walk func(n *html.Node) error
	walk = func(n *html.Node) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "template" {
			return nil
		}
		// EPUB 3 uses an unlinked span in a list item to label a
		// nested division. Keep that heading as a non-readable volume.
		liEntryIdx := -1
		if n.Type == html.ElementNode && n.Data == "li" {
			var label *html.Node
			hasChildren := false
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type != html.ElementNode {
					continue
				}
				if c.Data == "span" && label == nil {
					label = c
				}
				if c.Data == "ol" {
					hasChildren = true
				}
			}
			if hasChildren && label != nil {
				if title := epubNavLabel(label); title != "" {
					if len(entries) >= epubMaxTOCEntries {
						return fmt.Errorf("%w: epub toc entries exceed %d limit", repository.ErrInvalidArgument, epubMaxTOCEntries)
					}
					liEntryIdx = len(entries)
					entries = append(entries, tocEntry{Title: title, HasChild: true})
				}
			}
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			title := epubNavLabel(n)
			href := ""
			for _, a := range n.Attr {
				if a.Key == "href" {
					href = a.Val
				}
			}
			if title != "" {
				if len(entries) >= epubMaxTOCEntries {
					return fmt.Errorf("%w: epub toc entries exceed %d limit", repository.ErrInvalidArgument, epubMaxTOCEntries)
				}
				hasChildren := false
				if p := n.Parent; p != nil && p.Type == html.ElementNode && p.Data == "li" {
					for c := p.FirstChild; c != nil; c = c.NextSibling {
						if c.Type == html.ElementNode && c.Data == "ol" {
							hasChildren = true
							break
						}
					}
				}
				entries = append(entries, tocEntry{Title: title, Href: href, HasChild: hasChildren, SubtreeEnd: len(entries) + 1})
			}
			return nil
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			before := len(entries)
			if err := walk(c); err != nil {
				return err
			}
			if liEntryIdx < 0 && n.Type == html.ElementNode && n.Data == "li" &&
				c.Type == html.ElementNode && c.Data == "a" && len(entries) > before {
				liEntryIdx = before
			}
		}
		if liEntryIdx >= 0 {
			entries[liEntryIdx].SubtreeEnd = len(entries)
		}
		return nil
	}
	if err := walk(nav); err != nil {
		return nil, err
	}
	return entries, nil
}

// epubNavLabel prefers the existing visible label. For image-only entries,
// use authored alternative text without loading the image.
func epubNavLabel(n *html.Node) string {
	if text := normalizeEPUBNavLineWrap(textOfNode(n)); text != "" {
		return text
	}
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if epubHasHiddenAttribute(x) {
			return
		}
		if x.Type == html.ElementNode && x.Namespace == "" && x.Data == "template" {
			return
		}
		if x.Type == html.ElementNode && x.Data == "img" {
			for _, a := range x.Attr {
				if a.Key == "alt" {
					if alt := strings.TrimSpace(a.Val); alt != "" {
						if b.Len() > 0 {
							b.WriteByte(' ')
						}
						b.WriteString(alt)
					}
					break
				}
			}
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	if b.Len() != 0 {
		return b.String()
	}
	if !epubHasHiddenAttribute(n) {
		for _, a := range n.Attr {
			if a.Namespace == "" && a.Key == "aria-label" {
				return strings.TrimSpace(a.Val)
			}
		}
	}
	return ""
}

func textOfNode(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.ElementNode && x.Namespace == "" {
			if epubHasHiddenAttribute(x) {
				return
			}
			switch x.Data {
			case "template", "style":
				// Template contents and stylesheets are not visible navigation labels.
				return
			case "br":
				b.WriteByte(' ')
				return
			}
		}
		if x.Type == html.TextNode {
			b.WriteString(x.Data)
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// EPUB2 优先采用 spine 指定的目录，保留旧书中省略 media-type 的 ncx 约定。
func findEPUBNCX(pkg epubPackage, manifest map[string]epubManifestItem) (epubManifestItem, bool) {
	if pkg.Spine.TOC != "" {
		if item, ok := manifest[pkg.Spine.TOC]; ok {
			return item, true
		}
	}
	for _, item := range pkg.Manifest.Items {
		if item.MediaType == "application/x-dtbncx+xml" {
			return item, true
		}
	}
	item, ok := manifest["ncx"]
	return item, ok
}

// parseEPUB 解析 EPUB：元数据、封面、目录与正文。
func (s *ImportService) parseEPUB(ctx context.Context, file *os.File, size int64, fallbackTitle string) (*parsedBook, []string, error) {
	return s.parseEPUBWithOutputLimit(ctx, file, size, fallbackTitle, epubMaxChapterOutputBytes)
}

// parseEPUBWithOutputLimit uses the production parser with a limit that can only be lowered.
func (s *ImportService) parseEPUBWithOutputLimit(ctx context.Context, file *os.File, size int64, fallbackTitle string, outputLimit int64) (*parsedBook, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if outputLimit < 0 || outputLimit > epubMaxChapterOutputBytes {
		return nil, nil, fmt.Errorf("%w: invalid epub chapter output limit", repository.ErrInvalidArgument)
	}
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return nil, nil, fmt.Errorf("epub: open zip: %w", classifyEPUBReadError(err))
	}
	zr, err := indexEPUBZip(ctx, archive)
	if err != nil {
		return nil, nil, err
	}
	budget := &epubReadBudget{remaining: epubMaxTotalBytes}
	if err := checkEPUBDRM(ctx, zr, budget); err != nil {
		return nil, nil, err
	}

	containerRaw, err := readZipByName(ctx, zr, "META-INF/container.xml", budget)
	if err != nil {
		return nil, nil, fmt.Errorf("epub: %w", classifyEPUBReadError(err))
	}
	var ctr epubContainer
	if err := unmarshalEPUBXML(containerRaw, &ctr); err != nil {
		return nil, nil, fmt.Errorf("%w: epub: invalid container.xml: %w", repository.ErrInvalidArgument, err)
	}
	if len(ctr.Rootfiles) == 0 || strings.TrimSpace(ctr.Rootfiles[0].FullPath) == "" {
		return nil, nil, fmt.Errorf("%w: epub: missing container rootfile", repository.ErrInvalidArgument)
	}
	opfPath := resolveEPUBPath("", strings.TrimSpace(ctr.Rootfiles[0].FullPath))
	opfDir := path.Dir(opfPath)

	opfRaw, err := readZipByName(ctx, zr, opfPath, budget)
	if err != nil {
		return nil, nil, fmt.Errorf("epub: %w", classifyEPUBReadError(err))
	}
	var pkg epubPackage
	if err := unmarshalEPUBXML(opfRaw, &pkg); err != nil {
		return nil, nil, fmt.Errorf("%w: epub: invalid opf: %w", repository.ErrInvalidArgument, err)
	}

	pb := &parsedBook{}
	pb.Title = fallbackTitle
	// Preserve the previous last-title precedence when titles are present,
	// but do not let an empty trailing placeholder erase a real title.
	for i := len(pkg.Metadata.Titles) - 1; i >= 0; i-- {
		if title := strings.TrimSpace(pkg.Metadata.Titles[i].Value); title != "" {
			pb.Title = title
			break
		}
	}
	// Prefer an explicit, unambiguous main title over positional fallbacks.
	mainRef := ""
	for _, meta := range pkg.Metadata.Meta {
		if meta.Property != "title-type" || strings.TrimSpace(meta.Value) != "main" {
			continue
		}
		if id, ok := strings.CutPrefix(strings.TrimSpace(meta.Refines), "#"); ok && id != "" {
			if mainRef != "" && mainRef != id {
				mainRef = ""
				break
			}
			mainRef = id
		}
	}
	if mainRef != "" {
		matches, value := 0, ""
		for _, title := range pkg.Metadata.Titles {
			if title.ID == mainRef {
				matches++
				value = strings.TrimSpace(title.Value)
			}
		}
		if matches == 1 && value != "" {
			pb.Title = value
		}
	}
	// Keep the first named creator; some EPUBs lead with an empty placeholder.
	for _, creator := range pkg.Metadata.Creator {
		if author := strings.TrimSpace(creator.Value); author != "" {
			pb.Author = author
			break
		}
	}

	// A unique explicitly credited author takes precedence over a translator
	// or editor that happens to appear first in the creator list.
	authorRefs := make(map[string]bool)
	for _, meta := range pkg.Metadata.Meta {
		if meta.Property == "role" && meta.Scheme == "marc:relators" && strings.TrimSpace(meta.Value) == "aut" {
			if id, ok := strings.CutPrefix(strings.TrimSpace(meta.Refines), "#"); ok && id != "" {
				authorRefs[id] = true
			}
		}
	}
	authorCount, explicitAuthor := 0, ""
	for _, creator := range pkg.Metadata.Creator {
		if creator.Role == "aut" || authorRefs[creator.ID] {
			authorCount++
			explicitAuthor = strings.TrimSpace(creator.Value)
		}
	}
	if authorCount == 1 && explicitAuthor != "" {
		pb.Author = explicitAuthor
	}

	manifest := make(map[string]epubManifestItem, len(pkg.Manifest.Items))
	for _, it := range pkg.Manifest.Items {
		manifest[it.ID] = it
	}

	// 封面：优先 meta[name=cover] 指向的条目，其次 properties 含 cover-image。
	coverRejected := false
	coverID := ""
	for _, m := range pkg.Metadata.Meta {
		if strings.EqualFold(m.Name, "cover") {
			coverID = m.Content
		}
	}
	for _, it := range pkg.Manifest.Items {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if coverID != "" && it.ID == coverID {
			data, cerr := readEPUBCover(ctx, zr, resolveHref(opfDir, it.Href), budget)
			if errors.Is(cerr, errEPUBCoverTooLarge) {
				coverRejected = true
			} else if cerr != nil && !errors.Is(cerr, errEPUBEntryNotFound) {
				return nil, nil, cerr
			}
			if cerr == nil && len(data) != 0 {
				if ext, ok := coverExtensionForMediaType(coverMediaType(data)); ok {
					pb.Cover = data
					pb.CoverExt = ext
				} else {
					coverRejected = true
				}
			}
			break
		}
	}
	if pb.Cover == nil {
		for _, it := range pkg.Manifest.Items {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if (coverID != "" && it.ID == coverID) || !slices.Contains(strings.Fields(it.Properties), "cover-image") {
				continue
			}
			data, cerr := readEPUBCover(ctx, zr, resolveHref(opfDir, it.Href), budget)
			if errors.Is(cerr, errEPUBCoverTooLarge) {
				coverRejected = true
			} else if cerr != nil && !errors.Is(cerr, errEPUBEntryNotFound) {
				return nil, nil, cerr
			}
			if cerr == nil && len(data) != 0 {
				if ext, ok := coverExtensionForMediaType(coverMediaType(data)); ok {
					pb.Cover = data
					pb.CoverExt = ext
					break
				} else {
					coverRejected = true
				}
			}
		}
	}

	// 目录：EPUB3 nav 优先，回退 EPUB2 NCX。
	var toc []tocEntry
	tocDir := opfDir
	for _, it := range pkg.Manifest.Items {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if slices.Contains(strings.Fields(it.Properties), "nav") {
			navPath := resolveHref(opfDir, it.Href)
			data, nerr := readZipByName(ctx, zr, navPath, budget)
			if nerr != nil && !errors.Is(nerr, errEPUBEntryNotFound) {
				return nil, nil, nerr
			}
			if nerr == nil {
				parsedTOC, terr := parseEPUBNav(ctx, data)
				if terr != nil {
					return nil, nil, terr
				}
				if len(parsedTOC) != 0 {
					toc = parsedTOC
					tocDir = path.Dir(navPath)
					break
				}
			}
		}
	}
	if len(toc) == 0 {
		if ncxItem, ok := findEPUBNCX(pkg, manifest); ok {
			ncxPath := resolveHref(opfDir, ncxItem.Href)
			data, nerr := readZipByName(ctx, zr, ncxPath, budget)
			if nerr != nil && !errors.Is(nerr, errEPUBEntryNotFound) {
				return nil, nil, nerr
			}
			if nerr == nil {
				var ncx epubNCX
				if unmarshalEPUBXML(data, &ncx) == nil {
					tocDir = path.Dir(ncxPath)
					if ferr := flattenNCX(ctx, ncx.NavMap.Points, &toc); ferr != nil {
						return nil, nil, ferr
					}
				}
			}
		}
	}

	// 正文顺序：spine。
	spineOrder := make([]string, 0, len(pkg.Spine.ItemRefs))
	var auxiliary []string
	missingPrimary := false
	for _, ref := range pkg.Spine.ItemRefs {
		if it, ok := manifest[ref.IDRef]; ok {
			target := resolveHref(opfDir, it.Href)
			if ref.Linear == "no" {
				auxiliary = append(auxiliary, target)
			} else {
				spineOrder = append(spineOrder, target)
			}
		} else if ref.Linear != "no" {
			missingPrimary = true
		}
	}

	// Resolve the archive member independently from its fragment, retaining
	// TOC order and avoiding a second read of the same compressed member.
	type tocRef struct {
		entry       int
		fragment    string
		hasFragment bool
	}
	refs := make(map[string][]tocRef)
	for i, e := range toc {
		target := resolveHref(tocDir, e.Href)
		if target == "" {
			continue
		}
		_, fragment, has := strings.Cut(e.Href, "#")
		if has {
			if decoded, err := url.PathUnescape(fragment); err == nil {
				fragment = decoded
			} else {
				fragment = ""
			}
		}
		refs[target] = append(refs[target], tocRef{i, fragment, has})
	}
	type cachedSpineText struct {
		text     string
		title    string
		ok       bool
		segments map[int]string
	}
	spineCache := make(map[string]cachedSpineText, len(spineOrder))
	readSpineText := func(target string) (cachedSpineText, error) {
		if cached, hit := spineCache[target]; hit {
			return cached, nil
		}
		data, rerr := readZipByName(ctx, zr, target, budget)
		if rerr != nil {
			if errors.Is(rerr, errEPUBEntryNotFound) {
				spineCache[target] = cachedSpineText{}
				return cachedSpineText{}, nil
			}
			return cachedSpineText{}, rerr
		}
		group := refs[target]
		// A parent node pointing to the same file as a descendant (with no
		// fragment, or the exact same fragment as that descendant) acts as a
		// volume heading rather than duplicating its child's body.
		isParentContainer := func(ref tocRef) bool {
			entry := toc[ref.entry]
			if !entry.HasChild {
				return false
			}
			for _, other := range group {
				if other.entry > ref.entry && other.entry < entry.SubtreeEnd {
					if ref.fragment == "" || other.fragment == ref.fragment {
						return true
					}
				}
			}
			return false
		}
		hasFragments := false
		hasParentContainer := false
		var fragments []string
		var anchorRefs []tocRef
		for _, ref := range group {
			if isParentContainer(ref) {
				hasParentContainer = true
				continue
			}
			if ref.fragment != "" {
				hasFragments = true
			}
			fragments = append(fragments, ref.fragment)
			anchorRefs = append(anchorRefs, ref)
		}
		split := len(anchorRefs) > 1 && hasFragments
		if !split {
			fragments = nil
		}
		text, title, parts, perr := extractEPUBTextSegments(data, fragments)
		if perr != nil {
			if errors.Is(perr, repository.ErrInvalidArgument) {
				return cachedSpineText{}, perr
			}
			spineCache[target] = cachedSpineText{}
			return cachedSpineText{}, nil
		}
		item := cachedSpineText{text: text, title: title, ok: true}
		if split || hasParentContainer {
			item.segments = make(map[int]string, len(group))
			for _, ref := range group {
				item.segments[ref.entry] = ""
			}
			if split && parts != nil {
				for i, ref := range anchorRefs {
					item.segments[ref.entry] = parts[i]
				}
			} else if len(anchorRefs) > 0 {
				// Keep all readable text once. Preserve unresolved leaf positions as
				// empty chapters and parent rows as headings instead of cloning the body.
				item.segments[anchorRefs[0].entry] = text
			} else if len(group) > 0 {
				item.segments[group[len(group)-1].entry] = text
			}
		}
		spineCache[target] = item
		return item, nil
	}

	var chapters []parsedChapter
	readableChapters := 0
	outputRemaining := outputLimit
	acceptChapter := func(title, text string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		bodyBytes := int64(len(text))
		if bodyBytes > outputRemaining {
			return fmt.Errorf("%w: epub chapter output exceeds limit", repository.ErrInvalidArgument)
		}
		outputRemaining -= bodyBytes
		chapters = append(chapters, parsedChapter{Title: title, Content: text})
		readableChapters++
		return nil
	}
	used := make(map[string]bool)
	emitTOC := func(entryIndex int) error {
		entry := toc[entryIndex]
		if err := ctx.Err(); err != nil {
			return err
		}
		target := resolveHref(tocDir, entry.Href)
		var item cachedSpineText
		if target != "" {
			var rerr error
			item, rerr = readSpineText(target)
			if rerr != nil {
				return rerr
			}
		}
		if !item.ok || item.text == "" {
			// As with spine fallback, an empty extracted page is not readable.
			// Keep a parent node as a volume heading.
			if entry.HasChild {
				chapters = append(chapters, parsedChapter{Title: entry.Title, IsVolume: true})
			}
			return nil
		}
		title := entry.Title
		if title == "" {
			// A blank NCX label must not hide the readable chapter in the TOC.
			title = fmt.Sprintf("第 %d 节", readableChapters+1)
		}
		body := item.text
		if item.segments != nil {
			body = item.segments[entryIndex]
		} else if used[target] {
			// A second whole-document link is an alias. Keep structural
			// headings, but never copy the body into a second readable row.
			if !entry.HasChild {
				return nil
			}
			body = ""
		}
		if body == "" && entry.HasChild {
			chapters = append(chapters, parsedChapter{Title: title, IsVolume: true})
		} else if err := acceptChapter(title, body); err != nil {
			return err
		}
		used[target] = true
		return nil
	}

	// Append readable, unlisted documents in the normal spine sequence.
	appendSpine := func(order []string) error {
		for _, target := range order {
			if err := ctx.Err(); err != nil {
				return err
			}
			if used[target] {
				continue
			}
			item, rerr := readSpineText(target)
			if rerr != nil {
				return rerr
			}
			if !item.ok || strings.TrimSpace(item.text) == "" {
				continue
			}
			if len(chapters) >= epubMaxTOCEntries {
				return fmt.Errorf("%w: epub chapter count exceeds %d limit", repository.ErrInvalidArgument, epubMaxTOCEntries)
			}
			title := item.title
			if title == "" {
				title = fmt.Sprintf("第 %d 节", readableChapters+1)
			}
			if err := acceptChapter(title, item.text); err != nil {
				return err
			}
		}
		return nil
	}
	// Primary reading order is the spine. Navigation entries referring to
	// the same document keep their own relative anchor order. An unranked
	// heading/link is placed before the next ranked navigation entry, or
	// at the end if there is none, so explicit fallback links still survive.
	spineRank := make(map[string]int, len(spineOrder))
	for i, target := range spineOrder {
		if _, exists := spineRank[target]; !exists {
			spineRank[target] = i
		}
	}
	buckets := make([][]int, len(spineOrder)+1)
	rank := len(spineOrder)
	for i := len(toc) - 1; i >= 0; i-- {
		if index, ok := spineRank[resolveHref(tocDir, toc[i].Href)]; ok {
			rank = index
		}
		buckets[rank] = append(buckets[rank], i)
	}
	for rank, entries := range buckets {
		for i := len(entries) - 1; i >= 0; i-- {
			if len(chapters) >= epubMaxTOCEntries {
				return nil, nil, fmt.Errorf("%w: epub chapter count exceeds %d limit", repository.ErrInvalidArgument, epubMaxTOCEntries)
			}
			if err := emitTOC(entries[i]); err != nil {
				return nil, nil, err
			}
		}
		if rank < len(spineOrder) {
			if err := appendSpine(spineOrder[rank : rank+1]); err != nil {
				return nil, nil, err
			}
		}
	}

	// Explicit TOC links remain readable; if both primary paths yielded no
	// readable entry, preserve the legacy fallback for damaged EPUBs.
	if readableChapters == 0 {
		if err := appendSpine(auxiliary); err != nil {
			return nil, nil, err
		}
	}

	if len(chapters) == 0 {
		return nil, nil, fmt.Errorf("%w: no readable chapters in epub", repository.ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	pb.Chapters = chapters
	var warnings []string
	if coverRejected && len(pb.Cover) == 0 {
		warnings = append(warnings, "unsupported cover skipped")
	}
	// Every linear member has been visited by the TOC or the spine fallback.
	// A successfully parsed blank page is allowed. A missing member is not blank.
	for _, target := range spineOrder {
		if !spineCache[target].ok {
			missingPrimary = true
			break
		}
	}
	if missingPrimary {
		warnings = append(warnings, "部分 EPUB 主阅读文档缺失或无法解析，导入内容可能不完整")
	}
	return pb, warnings, nil
}
