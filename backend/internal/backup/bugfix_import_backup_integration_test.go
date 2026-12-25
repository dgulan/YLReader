//go:build integration && linux

package backup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/text/encoding/simplifiedchinese"
	"yreader/backend/internal/api"
	"yreader/backend/internal/migration"
	"yreader/backend/internal/pkg/storage"
	"yreader/backend/internal/service"
)

func TestBatch1RealImportBackupRestore(t *testing.T) {
	if os.Getenv("YLB_BATCH1_TEST_FIXTURE") != "/fixture" {
		t.Skip("requires isolated batch1 PG/Valkey fixture")
	}
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	base, err := os.MkdirTemp("/fixture", "e2e-")
	must(err)
	defer os.RemoveAll(base)
	must(os.Chmod(base, 0700))
	dsn := func(db, user string) string {
		return "host=/fixture/pg port=5432 sslmode=disable user=" + user + " dbname=" + db
	}
	pool := func(db, user string) *pgxpool.Pool {
		p, e := pgxpool.New(ctx, dsn(db, user))
		must(e)
		must(p.Ping(ctx))
		return p
	}
	dirs := map[string]string{}
	ids := map[string]string{}
	for _, db := range []string{"batch1_src", "batch1_fmt1", "batch1_fmt2"} {
		p := pool(db, "ylreader_migrator")
		var v string
		must(p.QueryRow(ctx, "SHOW server_version").Scan(&v))
		if !strings.HasPrefix(v, "16.16") {
			t.Fatal("not PG 16.16")
		}
		must(migration.UpV2(ctx, p))
		id, e := migration.CheckV2(ctx, p)
		must(e)
		ids[db] = id.InstanceID
		p.Close()
		dirs[db] = filepath.Join(base, db)
		must(os.Mkdir(dirs[db], 0700))
	}
	src := pool("batch1_src", "ylreader_app")
	st, e := storage.NewLocalFS(dirs["batch1_src"])
	must(e)
	auth, e := service.NewBrowserSessions(src, 30)
	must(e)
	pw := "Synthetic-batch1-login-only-48!"
	hash, e := service.HashPassword(pw)
	must(e)
	var uid uuid.UUID
	must(src.QueryRow(ctx, "INSERT INTO users(username,password_hash) VALUES('batch1', $1) RETURNING id", hash).Scan(&uid))
	_, _, secret, e := auth.Login(ctx, "batch1", pw, false)
	must(e)
	const origin = "https://fixture.invalid"
	a, e := api.NewBrowserAuth(auth, origin)
	must(e)
	books := service.NewBookService(src, st, nil).WithImportedCovers(true)
	handler := api.NewServer(api.Deps{Books: books}).BrowserHandler(a)
	importBook := func(name, kind string, data []byte) uuid.UUID {
		f, e := os.CreateTemp(base, "input-")
		must(e)
		defer f.Close()
		_, e = f.Write(data)
		must(e)
		_, e = f.Seek(0, 0)
		must(e)
		b, e := service.NewImportService(src, st, nil).ImportBook(ctx, uid, f, int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data)), name, kind, nil, nil)
		must(e)
		if !b.Created || b.Book.Version != 1 {
			t.Fatal("new import version not 1")
		}
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/books/"+b.Book.ID.String(), strings.NewReader(`{"version":1,"name":"Patched `+name+`"}`))
		req.Host = "fixture.invalid"
		req.TLS = &tls.ConnectionState{}
		req.Header.Set("Origin", origin)
		req.Header.Set("X-YLReader-CSRF", "1")
		req.Header.Set("X-YLReader-Account", uid.String())
		req.AddCookie(&http.Cookie{Name: "__Host-ylreader_sid", Value: secret})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("PATCH version 1: HTTP %d", rec.Code)
		}
		return b.Book.ID
	}
	txt := importBook("empty.txt", "txt", []byte("第一章\n第二章\n合成正文\n第三章\n最后一章内容"))
	var pngbuf bytes.Buffer
	must(png.Encode(&pngbuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	epub := func(coverName string, body []byte, withFallback bool) []byte {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		prop := ""
		if withFallback {
			prop = `<item id="real" href="real.png" properties="cover-image" media-type="image/png"/>`
		}
		entries := map[string][]byte{
			"META-INF/container.xml": []byte(`<container><rootfiles><rootfile full-path=" /OEBPS/content.opf "/></rootfiles></container>`),
			"OEBPS/content.opf":      []byte(fmt.Sprintf(`<package><metadata><meta name="cover" content="c"/></metadata><manifest><item id="c" href="%s" media-type="image/jpeg"/>%s<item id="p" href="a.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="p"/></spine></package>`, coverName, prop)),
			"OEBPS/a.xhtml":          body, "OEBPS/" + coverName: []byte("<html>not a raster</html>"),
		}
		if withFallback {
			entries["OEBPS/real.png"] = pngbuf.Bytes()
		}
		for n, b := range entries {
			w, e := z.Create(n)
			must(e)
			_, e = w.Write(b)
			must(e)
		}
		must(z.Close())
		return buf.Bytes()
	}
	gbk, e := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(`<meta charset="gbk"><h1>第一章</h1><p>合成正文</p>`))
	must(e)
	utf16body := []byte{0xff, 0xfe}
	for _, r := range utf16.Encode([]rune("<h1>第一章</h1><p>合成正文</p>")) {
		utf16body = binary.LittleEndian.AppendUint16(utf16body, r)
	}
	svg := importBook("svg.epub", "epub", epub("cover.svg", gbk, false))
	wrapped := importBook("wrapper.epub", "epub", epub("cover.xhtml", utf16body, true))
	verify := func(db string, p *pgxpool.Pool) {
		t.Helper()
		root := dirs[db]
		s, e := storage.NewLocalFS(root)
		must(e)
		cs := service.NewContentService(p, nil, nil, nil, s, nil)
		bs := service.NewBookService(p, s, nil).WithImportedCovers(true)
		zero := 0
		one := 1
		v, e := cs.Get(ctx, uid, txt, &zero, nil)
		must(e)
		if v.Content != "" {
			t.Fatal("empty chapter not preserved")
		}
		v, e = cs.Get(ctx, uid, txt, &one, nil)
		must(e)
		if !strings.Contains(v.Content, "合成正文") {
			t.Fatal("TXT reading changed")
		}
		for _, id := range []uuid.UUID{svg, wrapped} {
			v, e = cs.Get(ctx, uid, id, &zero, nil)
			must(e)
			if !strings.Contains(v.Content, "合成正文") {
				t.Fatal("EPUB reading changed")
			}
		}
		b, typ, e := bs.FetchCover(ctx, uid, wrapped)
		must(e)
		if !bytes.Equal(b, pngbuf.Bytes()) || typ != "image/png" {
			t.Fatal("raster cover changed")
		}
		if _, _, e = bs.FetchCover(ctx, uid, svg); e == nil {
			t.Fatal("invalid cover published")
		}
		report, e := CheckLibrary(ctx, root)
		must(e)
		if !report.OK {
			t.Fatal("library objects invalid")
		}
		t.Log(db, "empty TXT + GBK/UTF16 EPUB + cover + reading PASS")
	}
	// A synthetic trigger forces failure after the book transaction has begun.
	owner := pool("batch1_src", "ylreader_migrator")
	_, e = owner.Exec(ctx, `CREATE FUNCTION batch1_reject_chapter() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic chapter failure'; END $$; CREATE TRIGGER batch1_reject BEFORE INSERT ON chapters FOR EACH ROW EXECUTE FUNCTION batch1_reject_chapter()`)
	must(e)
	before, e := os.ReadDir(filepath.Join(dirs["batch1_src"], "local"))
	must(e)
	failData := []byte("第一章\n故障合成正文\n第二章\n故障合成内容")
	failFile, e := os.CreateTemp(base, "failed-import-")
	must(e)
	_, e = failFile.Write(failData)
	must(e)
	_, e = failFile.Seek(0, 0)
	must(e)
	_, e = service.NewImportService(src, st, nil).ImportBook(ctx, uid, failFile, int64(len(failData)), fmt.Sprintf("%x", sha256.Sum256(failData)), "failure.txt", "txt", nil, nil)
	failFile.Close()
	if e == nil {
		t.Fatal("injected mid-import DB failure did not fail")
	}
	var n int
	must(src.QueryRow(ctx, "SELECT count(*) FROM books WHERE user_id=$1", uid).Scan(&n))
	if n != 3 {
		t.Fatal("failed import left a book")
	}
	after, e := os.ReadDir(filepath.Join(dirs["batch1_src"], "local"))
	must(e)
	if len(before) != len(after) {
		t.Fatal("failed import left objects")
	}
	for i := range before {
		if before[i].Name() != after[i].Name() {
			t.Fatal("failed import altered existing objects")
		}
	}
	_, e = owner.Exec(ctx, `DROP TRIGGER batch1_reject ON chapters; DROP FUNCTION batch1_reject_chapter()`)
	must(e)
	owner.Close()
	t.Log("real mid-import DB failure rollback and object cleanup PASS")
	verify("batch1_src", src)
	src.Close()
	key := filepath.Join(base, "key")
	must(os.WriteFile(key, bytes.Repeat([]byte{42}, 32), 0600))
	archive1 := filepath.Join(base, "format1")
	archive2 := filepath.Join(base, "format2")
	manifest := filepath.Join(base, "manifest")
	o := V2Options{DSN: dsn("batch1_src", "ylreader_migrator"), Storage: dirs["batch1_src"], Instance: ids["batch1_src"], KeyFile: key, Archive: archive1, LibraryID: uuid.NewString(), LibraryManifest: manifest, Budget: DefaultAppBudget}
	_, e = V2Backup(ctx, o)
	must(e)
	t.Log("Format 1 backup PASS")
	must(SealLibrary(ctx, o))
	raw, e := os.ReadFile(manifest)
	must(e)
	o.LibraryDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	o.Archive = archive2
	_, e = AppBackup(ctx, o)
	must(e)
	t.Log("Format 2 backup PASS")
	must(filepath.WalkDir(dirs["batch1_src"], func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(dirs["batch1_src"], p)
		if e != nil {
			return e
		}
		if rel == "." {
			return nil
		}
		to := filepath.Join(dirs["batch1_fmt2"], rel)
		if d.IsDir() {
			return os.Mkdir(to, 0700)
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		return os.WriteFile(to, b, 0600)
	}))
	for i, db := range []string{"batch1_fmt1", "batch1_fmt2"} {
		o.DSN = dsn(db, "ylreader_migrator")
		o.Storage = dirs[db]
		o.Instance = ids[db]
		o.ValkeyURL = fmt.Sprintf("redis://:synthetic-batch1-only@127.0.0.1:%d/0", 6379+i)
		o.ValkeyRunID = os.Getenv(fmt.Sprintf("BATCH1_VALKEY_RUN%d", i+1))
		if i == 0 {
			o.Archive = archive1
			_, e = V2Restore(ctx, o)
		} else {
			o.Archive = archive2
			_, e = AppRestore(ctx, o)
		}
		must(e)
		p := pool(db, "ylreader_app")
		verify(db, p)
		p.Close()
	}
}
