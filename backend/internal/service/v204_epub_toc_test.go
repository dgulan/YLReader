package service

import (
	"fmt"
	"strings"
	"testing"
)

func TestV204EPUBUnanchoredFirstEntrySplitsWithFragments(t *testing.T) {
	body := `<html><body><div id=""></div><h1>第一章</h1><p>Alpha正文</p><h2 id="b">第二章</h2><p>Beta正文</p><h2 id="c">第三章</h2><p>Gamma正文</p></body></html>`

	cases := []struct {
		name  string
		files map[string]string
		wants []struct {
			title    string
			contains string
			excludes string
		}
	}{
		{
			name: "epub3_nav_two_entries_unanchored_first",
			files: map[string]string{
				"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
				"content.opf":            `<package><metadata><title>Unanchored First</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`,
				"nav.xhtml":              `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><a href="c.xhtml">第一章</a></li><li><a href="c.xhtml#b">第二章</a></li></ol></nav></body></html>`,
				"c.xhtml":                `<html><body><div id=""></div><h1>第一章</h1><p>Alpha正文</p><h2 id="b">第二章</h2><p>Beta正文</p></body></html>`,
			},
			wants: []struct {
				title, contains, excludes string
			}{
				{"第一章", "Alpha正文", "Beta正文"},
				{"第二章", "Beta正文", "Alpha正文"},
			},
		},
		{
			name: "epub2_ncx_three_entries_unanchored_first",
			files: map[string]string{
				"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
				"content.opf":            `<package><metadata><title>Unanchored First NCX</title></metadata><manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine toc="ncx"><itemref idref="c"/></spine></package>`,
				"toc.ncx":                `<ncx><navMap><navPoint><navLabel><text>第一章</text></navLabel><content src="c.xhtml"/></navPoint><navPoint><navLabel><text>第二章</text></navLabel><content src="c.xhtml#b"/></navPoint><navPoint><navLabel><text>第三章</text></navLabel><content src="c.xhtml#c"/></navPoint></navMap></ncx>`,
				"c.xhtml":                body,
			},
			wants: []struct {
				title, contains, excludes string
			}{
				{"第一章", "Alpha正文", "Beta正文"},
				{"第二章", "Beta正文", "Gamma正文"},
				{"第三章", "Gamma正文", "Beta正文"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, n := writeTestEPUBFile(t, tc.files)
			book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fallback")
			if err != nil {
				t.Fatalf("parseEPUB: %v", err)
			}
			if len(book.Chapters) != len(tc.wants) {
				t.Fatalf("chapter count=%d want %d: %+v", len(book.Chapters), len(tc.wants), book.Chapters)
			}
			for i, w := range tc.wants {
				ch := book.Chapters[i]
				if ch.IsVolume || ch.Title != w.title {
					t.Errorf("ch[%d]=(%q, isVol=%t) want (%q, false)", i, ch.Title, ch.IsVolume, w.title)
				}
				if !strings.Contains(ch.Content, w.contains) {
					t.Errorf("ch[%d] content=%q missing %q", i, ch.Content, w.contains)
				}
				if strings.Contains(ch.Content, w.excludes) {
					t.Errorf("ch[%d] content=%q unexpectedly contains %q", i, ch.Content, w.excludes)
				}
			}
		})
	}
}

func TestV204EPUBParentChildSameFileBecomesVolumeHeading(t *testing.T) {
	t.Run("epub2_ncx_parent_child_same_file_no_fragments", func(t *testing.T) {
		f, n := writeTestEPUBFile(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
			"content.opf":            `<package><metadata><title>Volume Dedup NCX</title></metadata><manifest><item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/><item id="c2" href="c2.xhtml" media-type="application/xhtml+xml"/></manifest><spine toc="ncx"><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
			"toc.ncx": `<ncx><navMap>` +
				`<navPoint><navLabel><text>上卷</text></navLabel><content src="c1.xhtml"/>` +
				`<navPoint><navLabel><text>第一章</text></navLabel><content src="c1.xhtml"/></navPoint>` +
				`<navPoint><navLabel><text>第二章</text></navLabel><content src="c2.xhtml"/></navPoint>` +
				`</navPoint></navMap></ncx>`,
			"c1.xhtml": `<html><body><p>第一章唯一正文</p></body></html>`,
			"c2.xhtml": `<html><body><p>第二章唯一正文</p></body></html>`,
		})
		book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fallback")
		if err != nil {
			t.Fatalf("parseEPUB: %v", err)
		}
		if len(book.Chapters) != 3 {
			t.Fatalf("chapters=%d want 3: %+v", len(book.Chapters), book.Chapters)
		}
		if !book.Chapters[0].IsVolume || book.Chapters[0].Title != "上卷" || book.Chapters[0].Content != "" {
			t.Fatalf("ch[0]=%+v want volume 上卷 with empty content", book.Chapters[0])
		}
		if book.Chapters[1].IsVolume || book.Chapters[1].Title != "第一章" || book.Chapters[1].Content != "第一章唯一正文" {
			t.Fatalf("ch[1]=%+v want 第一章 with body", book.Chapters[1])
		}
		if book.Chapters[2].IsVolume || book.Chapters[2].Title != "第二章" || book.Chapters[2].Content != "第二章唯一正文" {
			t.Fatalf("ch[2]=%+v want 第二章 with body", book.Chapters[2])
		}
	})

	t.Run("epub3_nav_multilevel_and_combined_unanchored_split", func(t *testing.T) {
		f, n := writeTestEPUBFile(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
			"content.opf":            `<package><metadata><title>Volume Dedup Nav</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/><item id="c2" href="c2.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
			"nav.xhtml": `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol>` +
				`<li><a href="c1.xhtml">第一部</a><ol>` +
				`<li><a href="c1.xhtml">上卷</a><ol>` +
				`<li><a href="c1.xhtml">第一章</a></li>` +
				`<li><a href="c1.xhtml#b">第二章</a></li>` +
				`</ol></li></ol></li>` +
				`<li><a href="c2.xhtml#a">下卷</a><ol>` +
				`<li><a href="c2.xhtml#a">第三章</a></li>` +
				`<li><a href="c2.xhtml#b">第四章</a></li>` +
				`</ol></li>` +
				`</ol></nav></body></html>`,
			"c1.xhtml": `<html><body><p>章一正文</p><h2 id="b">第二章</h2><p>章二正文</p></body></html>`,
			"c2.xhtml": `<html><body><h2 id="a">第三章</h2><p>章三正文</p><h2 id="b">第四章</h2><p>章四正文</p></body></html>`,
		})
		book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fallback")
		if err != nil {
			t.Fatalf("parseEPUB: %v", err)
		}
		want := []struct {
			title    string
			isVolume bool
			contains string
		}{
			{"第一部", true, ""},
			{"上卷", true, ""},
			{"第一章", false, "章一正文"},
			{"第二章", false, "章二正文"},
			{"下卷", true, ""},
			{"第三章", false, "章三正文"},
			{"第四章", false, "章四正文"},
		}
		if len(book.Chapters) != len(want) {
			t.Fatalf("chapters=%d want %d: %+v", len(book.Chapters), len(want), book.Chapters)
		}
		var combined strings.Builder
		for i, w := range want {
			ch := book.Chapters[i]
			if ch.Title != w.title || ch.IsVolume != w.isVolume {
				t.Errorf("ch[%d]=(%q, vol=%t) want (%q, vol=%t)", i, ch.Title, ch.IsVolume, w.title, w.isVolume)
			}
			if w.isVolume && ch.Content != "" {
				t.Errorf("volume ch[%d] must have empty content, got %q", i, ch.Content)
			}
			if !w.isVolume && !strings.Contains(ch.Content, w.contains) {
				t.Errorf("ch[%d] content=%q missing %q", i, ch.Content, w.contains)
			}
			combined.WriteString(ch.Content)
		}
		all := combined.String()
		for _, marker := range []string{"章一正文", "章二正文", "章三正文", "章四正文"} {
			if c := strings.Count(all, marker); c != 1 {
				t.Errorf("marker %q appeared %d times, want 1", marker, c)
			}
		}
	})

	t.Run("parent_with_distinct_prologue_file_and_distinct_fragment_preserved", func(t *testing.T) {
		f, n := writeTestEPUBFile(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
			"content.opf":            `<package><metadata><title>Distinct Parent Prose</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="v1" href="v1.xhtml" media-type="application/xhtml+xml"/><item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/><item id="c2" href="c2.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="v1"/><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
			"nav.xhtml": `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol>` +
				`<li><a href="v1.xhtml">卷一序言</a><ol><li><a href="c1.xhtml">第一章</a></li></ol></li>` +
				`<li><a href="c2.xhtml#intro">卷二导语</a><ol><li><a href="c2.xhtml#ch2">第二章</a></li></ol></li>` +
				`</ol></nav></body></html>`,
			"v1.xhtml": `<html><body><p>独立卷首语</p></body></html>`,
			"c1.xhtml": `<html><body><p>第一章正文</p></body></html>`,
			"c2.xhtml": `<html><body><div id="intro"><p>卷二导语正文</p></div><div id="ch2"><p>第二章正文</p></div></body></html>`,
		})
		book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fallback")
		if err != nil {
			t.Fatalf("parseEPUB: %v", err)
		}
		if len(book.Chapters) != 4 {
			t.Fatalf("chapters=%d want 4: %+v", len(book.Chapters), book.Chapters)
		}
		for i, wantText := range []string{"独立卷首语", "第一章正文", "卷二导语正文", "第二章正文"} {
			if book.Chapters[i].IsVolume || !strings.Contains(book.Chapters[i].Content, wantText) {
				t.Errorf("ch[%d]=%+v want readable chapter containing %q", i, book.Chapters[i], wantText)
			}
		}
	})

	t.Run("non_initial_unanchored_entry_falls_back_conservatively", func(t *testing.T) {
		f, n := writeTestEPUBFile(t, map[string]string{
			"META-INF/container.xml": `<container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`,
			"content.opf":            `<package><metadata><title>Trailing Unanchored</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c"/></spine></package>`,
			"nav.xhtml":              fmt.Sprintf(`<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><a href="c.xhtml#a">第一章</a></li><li><a href="c.xhtml">无效回指</a></li></ol></nav></body></html>`),
			"c.xhtml":                `<html><body><h1 id="a">第一章</h1><p>唯一正文</p></body></html>`,
		})
		book, _, err := (&ImportService{}).parseEPUB(t.Context(), f, n, "fallback")
		if err != nil {
			t.Fatalf("parseEPUB: %v", err)
		}
		var all string
		for _, ch := range book.Chapters {
			all += ch.Content
		}
		if strings.Count(all, "唯一正文") != 1 {
			t.Fatalf("expected body preserved exactly once, got %+v", book.Chapters)
		}
	})
}
