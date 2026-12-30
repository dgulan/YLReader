package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func audit205EPUB(t *testing.T, nav, href string) *parsedBook {
	t.Helper()
	file, size := writeTestEPUBFile(t, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"book.opf": fmt.Sprintf(`<package><metadata><title>Book</title></metadata>
            <manifest>
                <item id="n" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>
                <item id="a" href="%s" media-type="application/xhtml+xml"/>
                <item id="b" href="b.xhtml" media-type="application/xhtml+xml"/>
            </manifest>
            <spine><itemref idref="a"/><itemref idref="b"/></spine></package>`, href),
		"nav.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>TOC</title></head><body><nav epub:type="toc"><ol>` + nav + `<li><a href="b.xhtml">乙</a></li></ol></nav></body></html>`,
		"a.xhtml":   `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>A</title></head><body><p id="part1">BODY_A</p><p id="part2">BODY_A2</p></body></html>`,
		"b.xhtml":   `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>B</title></head><body><p>BODY_B</p></body></html>`,
	})
	book, warnings, err := new(ImportService).parseEPUB(context.Background(), file, size, "Book")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	return book
}

func TestAudit205EPUBSiblings(t *testing.T) {
	single := `<li><a href="a.xhtml">甲</a></li>`
	count := func(b *parsedBook) int {
		n := 0
		for _, c := range b.Chapters {
			n += strings.Count(c.Content, "BODY_A2")
		}
		return n
	}
	if count(audit205EPUB(t, single, "a.xhtml")) != 1 {
		t.Fatal("control failed")
	}
	book := audit205EPUB(t, single+`<li><a href="./a.xhtml">甲（别名）</a></li>`, "a.xhtml")
	if count(book) != 1 || len(book.Chapters) != 2 || book.Chapters[0].Title != "甲" || book.Chapters[1].Content != "BODY_B" {
		t.Errorf("unexpected duplicate or missing chapter: %+v", book.Chapters)
	}
}

func TestAudit205EPUBQuery(t *testing.T) {
	run := func(suffix string) string {
		href := "a.xhtml" + suffix
		b := audit205EPUB(t, `<li><a href="`+href+`#part1">甲</a></li><li><a href="`+href+`#part2">甲续</a></li>`, href)
		var chapters []string
		for _, c := range b.Chapters {
			chapters = append(chapters, c.Content)
		}
		return strings.Join(chapters, "|")
	}
	base := run("")
	if base != "BODY_A|BODY_A2|BODY_B" {
		t.Fatalf("control: %q", base)
	}
	if got := run("?v=2"); got != base {
		t.Errorf("S3-02 query URI: got %q, want %q", got, base)
	}
}

func TestAudit205EPUBEncodedDelimiters(t *testing.T) {
	if got := resolveHref("OPS", "a%3Fb%23c.xhtml?v=2#part1"); got != "OPS/a?b#c.xhtml" {
		t.Fatalf("literal delimiters changed: %q", got)
	}
}

func TestAudit205EPUBMissingSpineWarning(t *testing.T) {
	for _, tc := range []struct {
		linear string
		want   int
	}{
		{"yes", 1}, {"no", 0},
	} {
		f, n := writeTestEPUBFile(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`,
			"book.opf": fmt.Sprintf(`<package><manifest>
                <item id="a" href="missing.xhtml" media-type="application/xhtml+xml"/>
                <item id="b" href="b.xhtml" media-type="application/xhtml+xml"/>
                </manifest><spine><itemref idref="a" linear="%s"/><itemref idref="b"/></spine></package>`, tc.linear),
			"b.xhtml": `<html><body><p>BODY_B</p></body></html>`,
		})
		book, warnings, err := new(ImportService).parseEPUB(t.Context(), f, n, "Book")
		if err != nil {
			t.Fatal(err)
		}
		if len(book.Chapters) != 1 || book.Chapters[0].Content != "BODY_B" || len(warnings) != tc.want {
			t.Errorf("linear=%s chapters=%v warnings=%v", tc.linear, book.Chapters, warnings)
		}
	}
}
