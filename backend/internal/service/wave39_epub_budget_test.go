package service

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"yreader/backend/internal/repository"
)

// The candidate implements this private, downward-only boundary. The same
// fixture exercises the unmodified parser directly on the entry tree.
type wave39OutputParser interface {
	parseEPUBWithOutputLimit(context.Context, *os.File, int64, string, int64) (*parsedBook, []string, error)
}

const wave39ArchiveMax = 2048

func wave39Book(t *testing.T, navigation string, bodyB string) (*os.File, int64) {
	t.Helper()
	const container = `<container><rootfiles><rootfile full-path="book.opf" /></rootfiles></container>`
	const coverlessPackage = `<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata><dc:title>Small book</dc:title></metadata><manifest><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/><item id="toc" href="toc.xhtml" media-type="application/xhtml+xml" properties="nav"/></manifest><spine><itemref idref="a"/><itemref idref="b"/></spine></package>`
	packageDoc, navigationPath := coverlessPackage, "toc.xhtml"
	if strings.HasPrefix(navigation, "<ncx>") {
		packageDoc = strings.Replace(coverlessPackage, `href="toc.xhtml" media-type="application/xhtml+xml" properties="nav"`, `href="toc.ncx" media-type="application/x-dtbncx+xml"`, 1)
		packageDoc = strings.Replace(packageDoc, "<spine>", `<spine toc="toc">`, 1)
		navigationPath = "toc.ncx"
	}
	files := []struct {
		path string
		body string
	}{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", container},
		{"book.opf", packageDoc},
		{"a.xhtml", "<html><body><p>礼</p></body></html>"},
		{"b.xhtml", bodyB},
	}
	if navigation != "" {
		files = append(files, struct {
			path string
			body string
		}{navigationPath, navigation})
	}
	var raw bytes.Buffer
	archive := zip.NewWriter(&raw)
	decoded := 0
	for _, file := range files {
		decoded += len(file.body)
		if decoded > wave39ArchiveMax {
			t.Fatal("ordinary fixture input exceeded its audited ceiling")
		}
		part, err := archive.CreateHeader(&zip.FileHeader{Name: file.path, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if raw.Len() > wave39ArchiveMax || raw.Cap() > 2*wave39ArchiveMax {
		t.Fatal("ordinary ZIP or explicit buffer exceeded its audited ceiling")
	}
	p := filepath.Join(t.TempDir(), "ordinary.epub")
	if err := os.WriteFile(p, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	t.Logf("ordinary microfixture entries=%d archive_bytes=%d decoded_bytes=%d explicit_buffer_capacity=%d", len(files), raw.Len(), decoded, raw.Cap())
	return f, int64(raw.Len())
}

func wave39Parse(t *testing.T, f *os.File, size, limit int64) (*parsedBook, []string, error) {
	t.Helper()
	svc := &ImportService{}
	if parser, ok := any(svc).(wave39OutputParser); ok {
		t.Logf("actual parser: private downward-only cumulative limit=%d bytes", limit)
		return parser.parseEPUBWithOutputLimit(t.Context(), f, size, "fallback", limit)
	}
	t.Logf("actual entry parser: independent output limit absent; scaled expected bound=%d bytes", limit)
	return svc.parseEPUB(t.Context(), f, size, "fallback")
}

func wave39Summarize(t *testing.T, book *parsedBook, err error) (titles, bodies []string, volumes int) {
	t.Helper()
	if err != nil || book == nil {
		t.Fatalf("ordinary EPUB parsing failed: %v", err)
	}
	for _, c := range book.Chapters {
		titles = append(titles, c.Title)
		if c.IsVolume {
			volumes++
			continue
		}
		bodies = append(bodies, c.Content)
	}
	return titles, bodies, volumes
}

func wave39AtomicRejection(t *testing.T, f *os.File, size, limit int64) {
	t.Helper()
	book, warnings, err := wave39Parse(t, f, size, limit)
	if book != nil {
		chapterBytes := 0
		for _, c := range book.Chapters {
			if !c.IsVolume {
				chapterBytes += len(c.Content)
			}
		}
		t.Errorf("OUTPUT_BUDGET: published ordinary parse with %d chapters and %d UTF-8 body bytes at scaled bound %d", len(book.Chapters), chapterBytes, limit)
		return
	}
	if !errors.Is(err, repository.ErrInvalidArgument) || warnings != nil {
		t.Fatalf("wanted existing invalid-input classification and no partial result: book_nil=%t warnings=%d error=%v", book == nil, len(warnings), err)
	}
	if err.Error() != repository.ErrInvalidArgument.Error()+": epub chapter output exceeds limit" {
		t.Fatalf("wanted fixed output-limit diagnostic: %v", err)
	}
	t.Log("output budget rejection: no parsed book or warnings were published")
}

func TestWave39EPUBOutputBudget(t *testing.T) {
	const normalB = "<html><body><p>Go</p></body></html>"
	const emptyB = "<html><body><p> </p></body></html>"
	const partialNav = `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><a href="a.xhtml">First</a></li></ol></nav></body></html>`
	const volumeNav = `<ncx><navMap><navPoint><navLabel><text>Volume</text></navLabel><navPoint><navLabel><text>First</text></navLabel><content src="a.xhtml"/></navPoint><navPoint><navLabel><text>Empty</text></navLabel><content src="b.xhtml"/></navPoint></navPoint></navMap></ncx>`

	t.Run("spine_equal_utf8", func(t *testing.T) {
		f, n := wave39Book(t, "", normalB)
		book, _, err := wave39Parse(t, f, n, 5)
		titles, bodies, volumes := wave39Summarize(t, book, err)
		if len(titles) != 2 || !slices.Equal(bodies, []string{"礼", "Go"}) || volumes != 0 || n <= 5 {
			t.Fatal("normal spine ordering, UTF-8 exact equality or separate input accounting changed")
		}
		t.Log("exact 5 UTF-8 output bytes accepted with a larger raw EPUB input")
	})

	t.Run("spine_over_limit", func(t *testing.T) {
		f, n := wave39Book(t, "", normalB)
		wave39AtomicRejection(t, f, n, 4)
	})

	t.Run("navigation_volume_empty", func(t *testing.T) {
		f, n := wave39Book(t, volumeNav, emptyB)
		check := func(book *parsedBook, err error) {
			t.Helper()
			titles, bodies, volumes := wave39Summarize(t, book, err)
			// OPT-06 excludes blank leaves; the parent keeps its volume
			// marker and the readable UTF-8 body consumes exactly 3 bytes.
			if !slices.Equal(titles, []string{"Volume", "First"}) ||
				!slices.Equal(bodies, []string{"礼"}) || volumes != 1 ||
				!book.Chapters[0].IsVolume || book.Chapters[1].IsVolume {
				t.Fatalf("expected volume, readable chapter and no blank leaf: titles=%v bodies=%q volumes=%d", titles, bodies, volumes)
			}
		}
		book, _, err := (&ImportService{}).parseByType(t.Context(), f, n, "epub", "fallback")
		check(book, err)
		book, _, err = wave39Parse(t, f, n, 3)
		check(book, err)
		wave39AtomicRejection(t, f, n, 2)
	})

	t.Run("navigation_volume_readable", func(t *testing.T) {
		f, n := wave39Book(t, strings.Replace(volumeNav, "<text>Empty</text>", "<text>Second</text>", 1), normalB)
		book, _, err := (&ImportService{}).parseByType(t.Context(), f, n, "epub", "fallback")
		titles, bodies, volumes := wave39Summarize(t, book, err)
		if !slices.Equal(titles, []string{"Volume", "First", "Second"}) ||
			!slices.Equal(bodies, []string{"礼", "Go"}) || volumes != 1 ||
			!book.Chapters[0].IsVolume || book.Chapters[1].IsVolume || book.Chapters[2].IsVolume {
			t.Fatalf("expected ordered volume and both readable chapters: titles=%v bodies=%q volumes=%d", titles, bodies, volumes)
		}
	})

	t.Run("navigation_spine_shared_budget", func(t *testing.T) {
		f, n := wave39Book(t, partialNav, normalB)
		// Distinct ordinary documents. The TOC names the first; normal spine fallback adds the second.
		wave39AtomicRejection(t, f, n, 4)
	})

	t.Run("production_dispatch_defaults", func(t *testing.T) {
		f, n := wave39Book(t, partialNav, normalB)
		svc := &ImportService{}
		book, _, err := svc.parseByType(t.Context(), f, n, "epub", "fallback")
		titles, bodies, volumes := wave39Summarize(t, book, err)
		if len(titles) != 2 || titles[0] != "First" || !slices.Equal(bodies, []string{"礼", "Go"}) || volumes != 0 || book.Title != "Small book" {
			t.Fatal("ordinary production dispatch, metadata, TOC and spine fallback changed")
		}
	})

	t.Run("canceled_and_io_class", func(t *testing.T) {
		f, n := wave39Book(t, "", normalB)
		svc := &ImportService{}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		book, _, err := svc.parseByType(ctx, f, n, "epub", "fallback")
		if book != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled parsing: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		book, _, err = svc.parseByType(t.Context(), f, n, "epub", "fallback")
		if book != nil || !errors.Is(err, os.ErrClosed) || errors.Is(err, repository.ErrInvalidArgument) {
			t.Fatalf("ordinary local read error classification: %v", err)
		}
	})

	t.Run("invalid_archive_class", func(t *testing.T) {
		const ordinaryNonArchive = "not an EPUB"
		p := filepath.Join(t.TempDir(), "invalid.epub")
		if err := os.WriteFile(p, []byte(ordinaryNonArchive), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		svc := &ImportService{}
		book, _, err := svc.parseByType(t.Context(), f, int64(len(ordinaryNonArchive)), "epub", "fallback")
		if book != nil || !errors.Is(err, repository.ErrInvalidArgument) {
			t.Fatalf("ordinary malformed archive classification: %v", err)
		}
	})
}
