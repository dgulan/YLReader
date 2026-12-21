//go:build integration

package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
	"yreader/backend/internal/api"
	"yreader/backend/internal/engine/fetcher"
)

func opt08EPUBNavDocument(t *testing.T, nav string) []byte {
	t.Helper()
	data := resumeEPUB3Book(t, "")
	src, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range src.File {
		w, err := z.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == "OEBPS/nav.xhtml" {
			_, err = io.WriteString(w, "<html><body>"+nav+"</body></html>")
		} else {
			rd, e := f.Open()
			if e != nil {
				t.Fatal(e)
			}
			_, err = io.Copy(w, rd)
			rd.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
func TestOPT08ExcludeInertEPUBNavStructure(t *testing.T) {
	const tocOpen = `<nav epub:type="toc"><ol>`
	const closeNav = `</ol></nav>`
	const real = `<li><a href="body.xhtml">第一章<br/>晨</a></li>`
	const fake = `<li><a href="body.xhtml">隐藏章节</a></li>`
	const realVolume = `<li><span>上卷</span><ol>` + real + `</ol></li>`
	for _, tc := range []struct {
		name, nav     string
		titles        []string
		templateCount int
	}{
		{"before_real", `<template>` + tocOpen + fake + closeNav + `</template>` + tocOpen + real + closeNav, []string{"第一章 晨"}, 1},
		{"inside_real", tocOpen + `<template><li><span>假卷</span><ol>` + fake + `</ol></li></template>` + realVolume + closeNav, []string{"上卷", "第一章 晨"}, 1},
		{"only_inert", `<template>` + tocOpen + fake + closeNav + `</template>`, []string{"第 1 节"}, 1},
		{"normal_multi_nav", `<nav epub:type="landmarks"><ol>` + fake + closeNav + tocOpen + realVolume + closeNav, []string{"上卷", "第一章 晨"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := html.Parse(strings.NewReader("<html><body>" + tc.nav + "</body></html>"))
			if err != nil {
				t.Fatal(err)
			}
			inTemplate := 0
			var walk func(*html.Node, bool)
			walk = func(n *html.Node, hidden bool) {
				if n.Type == html.ElementNode && n.Namespace == "" && n.Data == "template" {
					hidden = true
				}
				if n.Type == html.ElementNode && n.Data == "a" && hidden {
					inTemplate++
				}
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					walk(child, hidden)
				}
			}
			walk(root, false)
			if inTemplate != tc.templateCount {
				t.Fatalf("fixture parser shape: template links=%d want=%d", inTemplate, tc.templateCount)
			}
			server, db := newTestServer(t, mockFetcher{fn: func(context.Context, string, http.Header) (*fetcher.Response, error) {
				t.Fatal("local EPUB must not fetch")
				return nil, nil
			}})
			base := server.URL + "/api/v1"
			_, u, p := seedUser(t, db)
			token := login(t, base, u, p)
			st, raw := importBook(t, base, token, tc.name+".epub", nil, nil, opt08EPUBNavDocument(t, tc.nav))
			if st != http.StatusCreated {
				t.Fatalf("EPUB import %d %s", st, raw)
			}
			doc := decodeImport(t, raw)
			path := base + "/books/" + doc.Book.ID.String()
			st, raw = doJSON(t, http.MethodGet, path+"/chapters", token, nil)
			var got api.ChapterList
			if err := json.Unmarshal(raw, &got); st != 200 || err != nil {
				t.Fatalf("TOC %d %v", st, err)
			}
			var titles []string
			indicesOK := len(got.Items) > 0
			for index, it := range got.Items {
				titles = append(titles, it.Title)
				if index == len(got.Items)-1 {
					indicesOK = indicesOK && !it.IsVolume && it.ChapterIndex != nil && *it.ChapterIndex == 0 && it.Url != ""
				} else {
					indicesOK = indicesOK && it.IsVolume && it.ChapterIndex == nil
				}
			}
			if !slices.Equal(titles, tc.titles) || doc.ChapterCount != 1 || !indicesOK {
				t.Errorf("OPT08_INERT_NAV_LEAK: titles=%q want=%q count=%d indices_ok=%t", titles, tc.titles, doc.ChapterCount, indicesOK)
			}
			st, body := getContent(t, base, token, doc.Book.ID.String(), "?chapter_index=0")
			if st != 200 || strings.TrimSpace(body.Content) != "本章正文。" {
				t.Fatalf("unexpected body %d %q", st, body.Content)
			}
		})
	}
}
