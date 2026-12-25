package service

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/encoding/simplifiedchinese"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/repository"
	"yreader/backend/internal/repository/testutil"
)

func batch1EPUB(t *testing.T, root, coverName, cover, fallback, body string) (*os.File, int64) {
	t.Helper()
	manifest := fmt.Sprintf(`<package><metadata><meta name="cover" content="c"/></metadata><manifest><item id="c" href="%s" media-type="image/jpeg"/>%s<item id="p" href="a.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="p"/></spine></package>`, coverName, fallback)
	entries := map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="` + root + `"/></rootfiles></container>`, "OEBPS/content.opf": manifest, "OEBPS/a.xhtml": body, "OEBPS/" + strings.Split(coverName, "#")[0]: cover, "OEBPS/real.png": "\x89PNG\r\n\x1a\nsynthetic"}
	return writeTestEPUBFile(t, entries)
}
func TestYLB001CoverWhitelistAndFallback(t *testing.T) {
	for _, tc := range []struct{ name, cover, prop, want string }{
		{"cover.svg", "<svg/>", "", ""},
		{"cover.xhtml", "<html>wrap</html>", `<item id="real" href="real.png" properties="cover-image"/>`, "png"},
		{"cover.jfif#frag", "\xff\xd8\xffsynthetic", "", "jpg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, n := batch1EPUB(t, "OEBPS/content.opf", tc.name, tc.cover, tc.prop, "<p>text</p>")
			b, _, e := (&ImportService{}).parseEPUB(t.Context(), f, n, "test")
			if e != nil || b.CoverExt != tc.want || (tc.want == "" && len(b.Cover) != 0) || (tc.want != "" && len(b.Cover) == 0) {
				t.Fatalf("cover extension=%q err=%v", b.CoverExt, e)
			}
		})
	}
}
func batch1UTF16(s string) []byte {
	raw := []byte{0xff, 0xfe}
	for _, v := range utf16.Encode([]rune(s)) {
		raw = binary.LittleEndian.AppendUint16(raw, v)
	}
	return raw
}
func TestYLB002EncodedTextAndNav(t *testing.T) {
	const body = "<html><body><h1>第一章</h1><p>正文阅读</p></body></html>"
	gbk, e := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(`<meta charset="gbk">` + body))
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range []struct {
		name string
		raw  []byte
	}{{"GBK", gbk}, {"UTF16", batch1UTF16(body)}} {
		t.Run(x.name, func(t *testing.T) {
			text, title, e := extractEPUBText(x.raw)
			if e != nil || !utf8.ValidString(text) || !strings.Contains(text, "正文阅读") || title != "第一章" {
				t.Fatalf("valid decoded text/title required; err=%v", e)
			}
		})
	}
	nav := batch1UTF16(`<html xmlns:epub="http://www.idpf.org/2007/ops"><nav epub:type="toc"><ol><li><a href="a.xhtml">第一章</a></li></ol></nav></html>`)
	entries, e := parseEPUBNav(t.Context(), nav)
	if e != nil || len(entries) != 1 || entries[0].Title != "第一章" {
		t.Fatalf("UTF16 nav invalid: %v", e)
	}
	if _, _, e = extractEPUBText([]byte{0xef, 0xbb, 0xbf, 0xff}); !errors.Is(e, repository.ErrInvalidArgument) {
		t.Fatalf("malformed BOM accepted: %v", e)
	}
}
func TestYLB020ContainerPath(t *testing.T) {
	f, n := batch1EPUB(t, " /OEBPS/content.opf ", "cover.png", "\x89PNG\r\n\x1a\n", "", "<p>readable</p>")
	if _, _, e := (&ImportService{}).parseEPUB(t.Context(), f, n, "test"); e != nil {
		t.Fatal(e)
	}
}

type batch1CanceledRow struct{ cancel context.CancelFunc }

func (r batch1CanceledRow) Scan(...any) error { r.cancel(); return context.Canceled }

type batch1RollbackTx struct {
	pgx.Tx
	cancel     context.CancelFunc
	rollbackOK bool
}

func (t *batch1RollbackTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return batch1CanceledRow{t.cancel}
}
func (t *batch1RollbackTx) Rollback(ctx context.Context) error {
	d, ok := ctx.Deadline()
	t.rollbackOK = ctx.Err() == nil && ok && time.Until(d) > 0 && time.Until(d) <= 5*time.Second
	return nil
}

type batch1RollbackPool struct {
	transactionPool
	tx *batch1RollbackTx
}

func (p batch1RollbackPool) Begin(context.Context) (pgx.Tx, error) { return p.tx, nil }
func TestYLB018RollbackIndependentDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tx := &batch1RollbackTx{cancel: cancel}
	s := NewImportService(nil, noopStorage{}, nil)
	s.pool = batch1RollbackPool{tx: tx}
	e := s.importTx(ctx, uuid.New(), &repository.BookSource{}, &repository.Book{}, nil, 1, "last")
	if !errors.Is(e, context.Canceled) || !tx.rollbackOK {
		t.Fatalf("rollback lacks independent bounded live context: %v", e)
	}
}
func TestYLB017ImportVersionRealPG(t *testing.T) {
	pool := testutil.TestPool(t)
	uid := seedUserForServiceTest(t, pool)
	st, e := storage.NewLocalFS(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.CreateTemp(t.TempDir(), "book")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	body := "第一章\n正文\n第二章\n内容"
	if _, e = f.WriteString(body); e != nil {
		t.Fatal(e)
	}
	f.Seek(0, 0)
	got, e := NewImportService(pool, st, nil).ImportBook(t.Context(), uid, f, int64(len(body)), strings.Repeat("a", 64), "sample.txt", "txt", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	want, e := repository.NewBookRepository().Get(t.Context(), pool, uid, got.Book.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Book.Version != 1 || want.Version != got.Book.Version {
		t.Fatalf("response version=%d persisted=%d", got.Book.Version, want.Version)
	}
	title := "new title"
	if _, e = repository.NewBookRepository().UpdateMeta(t.Context(), pool, uid, got.Book.ID, repository.BookPatch{Name: &title}, got.Book.Version); e != nil {
		t.Fatal(e)
	}
}
