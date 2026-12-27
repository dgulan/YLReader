package service

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"yreader/backend/internal/engine/fetcher"
	"yreader/backend/internal/engine/sandbox"
	"yreader/backend/internal/repository"
)

func TestFixAuditP1_6EmptyFirst(t *testing.T) {
	calls := 0
	ft := wave08Fetcher(func(_ context.Context, u string) (*fetcher.Response, error) {
		calls++
		body := `<div></div><a class="next" href="/2">next</a>`
		if calls > 1 {
			body = `<div id="content">second only</div>`
		}
		return &fetcher.Response{StatusCode: 200, FinalURL: u, Body: []byte(body)}, nil
	})
	got, e := (&ContentService{ft: ft}).fetchContent(t.Context(), contentRules{Content: "#content@text", NextContentURL: "a.next@href"}, "https://fixture.invalid/1")
	if got != "" || !errors.Is(e, sandbox.ErrRuleExecution) || calls != 1 {
		t.Fatalf("first missing page succeeded text=%q err=%v calls=%d", got, e, calls)
	}
}
func TestFixAuditP2_11CacheKinds(t *testing.T) {
	s := &JobService{content: &ContentService{ft: wave08Fetcher(nil)}, health: &SourceHealthService{}}
	if got := strings.Join(s.executableKinds(), ","); got != "source_health" {
		t.Fatalf("nil cache kinds %q", got)
	}
}
func TestFixAuditP2_12CancelledFlight(t *testing.T) {
	c, e := openCoverCache(t.Context(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer func() { c.stop(); c.root.Close(); c.lock.Close() }()
	key := coverCacheKey(uuid.New(), uuid.New(), []string{"fixture"})
	firstStarted, firstRelease := make(chan struct{}), make(chan struct{})
	secondStarted, secondRelease := make(chan struct{}), make(chan struct{})
	var firstClosed, secondClosed bool
	defer func() {
		if !firstClosed {
			close(firstRelease)
		}
		if !secondClosed {
			close(secondRelease)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	firstDone := make(chan error, 1)
	go func() {
		_, _, e := c.get(ctx, key, func(context.Context) ([]byte, string, error) {
			close(firstStarted)
			<-firstRelease
			return nil, "", context.Canceled
		})
		firstDone <- e
	}()
	<-firstStarted
	c.mu.Lock()
	oldFlight := c.flights[key]
	c.mu.Unlock()
	cancel()
	if e := <-firstDone; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	secondDone := make(chan error, 1)
	go func() {
		_, _, e := c.get(t.Context(), key, func(context.Context) ([]byte, string, error) {
			close(secondStarted)
			<-secondRelease
			return []byte("fresh"), "text/plain", nil
		})
		secondDone <- e
	}()
	select {
	case <-secondStarted:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("new caller attached to cancelled flight")
	}
	c.mu.Lock()
	newFlight := c.flights[key]
	c.mu.Unlock()
	if newFlight == nil || newFlight == oldFlight {
		t.Fatal("new flight missing")
	}
	close(firstRelease)
	firstClosed = true
	<-oldFlight.done
	c.mu.Lock()
	got := c.flights[key]
	c.mu.Unlock()
	if got != newFlight {
		t.Fatal("old producer deleted replacement flight")
	}
	close(secondRelease)
	secondClosed = true
	if e := <-secondDone; e != nil {
		t.Fatal(e)
	}
}
func auditEPUB(t *testing.T, cover bool, meta bool) (*os.File, int64) {
	t.Helper()
	opf := `<package><metadata><title>fixture</title></metadata><manifest><item id="nav" href="nav.xhtml" properties="nav"/><item id="a" href="a.xhtml" media-type="application/xhtml+xml"/><item id="b" href="b.xhtml" media-type="application/xhtml+xml"/><item id="c" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="a"/><itemref idref="b"/><itemref idref="c"/></spine></package>`
	if cover {
		prop := ` properties="cover-image"`
		if meta {
			prop = ""
			opf = strings.Replace(opf, "</metadata>", `<meta name="cover" content="cover"/></metadata>`, 1)
		}
		opf = strings.Replace(opf, "</manifest>", `<item id="cover" href="cover.png" media-type="image/png"`+prop+`/></manifest>`, 1)
	}
	f, e := os.Create(filepath.Join(t.TempDir(), "book.epub"))
	if e != nil {
		t.Fatal(e)
	}
	z := zip.NewWriter(f)
	files := map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`, "book.opf": opf, "nav.xhtml": `<html xmlns:epub="http://www.idpf.org/2007/ops"><body><nav epub:type="toc"><ol><li><a href="a.xhtml">First</a></li><li><a href="c.xhtml">Third</a></li></ol></nav></body></html>`, "a.xhtml": "<p>Alpha</p>", "b.xhtml": "<p>Beta</p>", "c.xhtml": "<p>Gamma</p>"}
	if cover {
		files["cover.png"] = strings.Repeat("x", maxImportCoverBytes+1)
	}
	for k, v := range files {
		w, e := z.CreateHeader(&zip.FileHeader{Name: k, Method: zip.Store})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(v)); e != nil {
			t.Fatal(e)
		}
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	n, e := f.Stat()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	return f, n.Size()
}
func TestFixAuditP2_16SpineOrder(t *testing.T) {
	f, n := auditEPUB(t, false, false)
	b, _, e := (&ImportService{}).parseEPUB(t.Context(), f, n, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	var bodies []string
	for _, c := range b.Chapters {
		bodies = append(bodies, c.Content)
	}
	if strings.Join(bodies, ",") != "Alpha,Beta,Gamma" {
		t.Fatalf("wrong spine order %q", bodies)
	}
}
func TestFixAuditP2_17LargeCover(t *testing.T) {
	for _, meta := range []bool{true, false} {
		t.Run(map[bool]string{true: "meta", false: "property"}[meta], func(t *testing.T) {
			f, n := auditEPUB(t, true, meta)
			b, w, e := (&ImportService{}).parseEPUB(t.Context(), f, n, "fixture")
			if e != nil || b == nil || len(b.Chapters) != 3 || len(b.Cover) != 0 || !strings.Contains(strings.Join(w, ","), "unsupported cover skipped") {
				t.Fatalf("oversized cover rejected entire valid book: %v %v", e, w)
			}
		})
	}
}
func TestFixAuditP2_14IntroCharset(t *testing.T) {
	target := os.Getenv("AUDIT_CHARSET_URL")
	if target == "" {
		t.Skip("isolated fixture required")
	}
	if !strings.HasPrefix(target, "http://192.0.2.23:8080/") {
		t.Fatal("not isolated fixture")
	}
	charset := "gbk"
	src := &repository.BookSource{BookSourceURL: target, Charset: &charset, Rules: []byte(`{"bookInfo":{"intro":"a[data-label='掳ABC']@text"}}`)}
	got, e := NewBookService(nil, nil, nil).WithFetcher(fetcher.New(fetcher.Config{}), nil).fetchBookIntro(t.Context(), src, target)
	if e != nil || got != "synthetic" {
		t.Fatalf("GBK intro %q %v", got, e)
	}
}
