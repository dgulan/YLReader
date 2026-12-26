package service

import (
	"fmt"
	"strings"
	"testing"
)

func TestDataImportEPUBAnchors(t *testing.T) {
	for _, tc := range []struct {
		name, nav, body string
		wants           []string
	}{
		{"two", `<li><a href="c.xhtml#a">One</a></li><li><a href="c.xhtml#b">Two</a></li>`, `<h1 id="a">One</h1><p>甲Alpha</p><h1 id="b">Two</h1><p>乙Beta</p>`, []string{"Alpha", "Beta"}},
		{"three", `<li><a href="c.xhtml#a">One</a></li><li><a href="c.xhtml#b">Two</a></li><li><a href="c.xhtml#c">Three</a></li>`, `<p>前言</p><h1 id="a">One</h1><p>Alpha</p><a name="b"></a><p>Beta</p><h1 id="c">Three</h1><p>Gamma</p>`, []string{"Alpha", "Beta", "Gamma"}},
		{"missing", `<li><a href="c.xhtml#a">One</a></li><li><a href="c.xhtml#missing">Two</a></li>`, `<h1 id="a">One</h1><p>Alpha</p><p>Beta</p>`, []string{"Alpha"}},
		{"duplicate", `<li><a href="c.xhtml#a">One</a></li><li><a href="c.xhtml#b">Two</a></li>`, `<h1 id="a">One</h1><p>Alpha</p><h2 id="b">Two</h2><p>Beta</p><h2 id="b">Duplicate</h2>`, []string{"Alpha"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, n := writeTestEPUBFile(t, map[string]string{
				"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
				"content.opf":            `<package><metadata><title>Data import fixture</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`,
				"nav.xhtml":              fmt.Sprintf(`<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol>%s</ol></nav></body></html>`, tc.nav),
				"c.xhtml":                `<html><body>` + tc.body + `</body></html>`})
			b, _, e := (&ImportService{}).parseEPUB(t.Context(), f, n, "fixture")
			if e != nil {
				t.Fatal(e)
			}
			var all string
			var bodies []string
			for _, c := range b.Chapters {
				if c.Content != "" {
					bodies = append(bodies, c.Content)
				}
				all += c.Content
			}
			t.Logf("readable bodies %q", bodies)
			if len(bodies) != len(tc.wants) {
				t.Errorf("readable count %d want %d", len(bodies), len(tc.wants))
			}
			for i, marker := range tc.wants {
				if i >= len(bodies) || !strings.Contains(bodies[i], marker) {
					t.Errorf("chapter %d missing %s", i, marker)
				}
			}
			for _, marker := range []string{"Alpha", "Beta", "Gamma", "前言"} {
				if strings.Contains(tc.body, marker) && strings.Count(all, marker) != 1 {
					t.Errorf("marker %s must be preserved exactly once", marker)
				}
			}
		})
	}
}

func TestDataImportEPUBNCXVolume(t *testing.T) {
	f, n := writeTestEPUBFile(t, map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
		"content.opf":            `<package><metadata><title>Data import fixture</title></metadata><manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/><item id="d" href="d.xhtml" media-type="application/xhtml+xml"/></manifest><spine toc="ncx"><itemref idref="c"/><itemref idref="d"/></spine></package>`,
		"toc.ncx":                `<ncx><navMap><navPoint><navLabel><text>Volume</text></navLabel><content src="c.xhtml"/><navPoint><navLabel><text>One</text></navLabel><content src="c.xhtml#a"/></navPoint><navPoint><navLabel><text>Two</text></navLabel><content src="c.xhtml#b"/></navPoint></navPoint><navPoint><navLabel><text>Single</text></navLabel><content src="d.xhtml#missing"/></navPoint></navMap></ncx>`,
		"c.xhtml":                `<html><body><h1 id="a">甲</h1><p>Alpha</p><h1 id="b">乙</h1><p>Beta</p></body></html>`,
		"d.xhtml":                `<html><body><p>Single body survives</p></body></html>`,
	})
	book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if len(book.Chapters) != 4 || !book.Chapters[0].IsVolume || book.Chapters[0].Content != "" || !strings.Contains(book.Chapters[1].Content, "Alpha") || strings.Contains(book.Chapters[1].Content, "Beta") || !strings.Contains(book.Chapters[2].Content, "Beta") || !strings.Contains(book.Chapters[3].Content, "Single body survives") {
		t.Fatalf("bad NCX volume, anchor or single-document fallback: %+v", book.Chapters)
	}
}
