package backup

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"yreader/backend/internal/pkg/storage"
)

const inventoryMagic = "YLREADER-LIBRARY-1"
const maxChapterFile = 64 << 20
const maxCoverFile = 8 << 20

type libraryEntry struct {
	name string
	size int64
	hash string
}
type libraryTotals struct{ objects, bytes int64 }

func inventoryHeader(sc *bufio.Scanner, id string) error {
	if !validV2ID(id) || !sc.Scan() || sc.Text() != inventoryMagic+"\t"+id {
		return ErrObjectReferences
	}
	return nil
}
func inventoryEntry(line string) (libraryEntry, error) {
	z := strings.Split(line, "\t")
	if len(z) != 3 || !v2ObjectName.MatchString(z[0]) || !v2HexHash(z[2]) {
		return libraryEntry{}, ErrObjectReferences
	}
	n, e := strconv.ParseInt(z[1], 10, 64)
	max := int64(maxChapterFile)
	if strings.Contains(path.Base(z[0]), "cover.") {
		max = maxCoverFile
	}
	if e != nil || n < 0 || (!strings.HasSuffix(z[0], ".txt") && n == 0) || n > max || strconv.FormatInt(n, 10) != z[1] {
		return libraryEntry{}, ErrObjectReferences
	}
	return libraryEntry{z[0], n, z[2]}, nil
}

var errInvalidLibraryUTF8 = errors.New("invalid UTF-8 in library chapter")

func libraryDigest(ctx context.Context, r *os.Root, name string) (libraryEntry, error) {
	x, e := libraryDigestChecked(ctx, r, name)
	if errors.Is(e, errInvalidLibraryUTF8) {
		return libraryEntry{}, ErrObjectReferences
	}
	return x, e
}

func libraryDigestChecked(ctx context.Context, r *os.Root, name string) (libraryEntry, error) {
	// Under the existing exclusive volume lease. Reject even in-volume symlinks.
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		s, e := r.Lstat(dir)
		if e != nil || !s.IsDir() {
			return libraryEntry{}, ErrObjectReferences
		}
	}
	z, e := r.Lstat(name)
	if e != nil || !z.Mode().IsRegular() {
		return libraryEntry{}, ErrObjectReferences
	}
	max := int64(maxChapterFile)
	textFile := strings.HasSuffix(name, ".txt")
	if !textFile {
		max = maxCoverFile
	}
	if z.Size() < 0 || (!textFile && z.Size() == 0) || z.Size() > max {
		return libraryEntry{}, ErrObjectReferences
	}
	f, e := r.Open(name)
	if e != nil {
		return libraryEntry{}, ErrObjectReferences
	}
	defer f.Close()
	v, e := f.Stat()
	if e != nil || !os.SameFile(z, v) {
		return libraryEntry{}, ErrObjectReferences
	}
	h := sha256.New()
	limited := &io.LimitedReader{R: &appContextReader{ctx, f}, N: z.Size() + 1}
	if textFile {
		rr := bufio.NewReaderSize(io.TeeReader(limited, h), 64<<10)
		for {
			ru, w, err := rr.ReadRune()
			if err == io.EOF {
				break
			}
			if err != nil {
				return libraryEntry{}, ErrObjectReferences
			}
			if ru == utf8.RuneError && w == 1 {
				return libraryEntry{}, errInvalidLibraryUTF8
			}
		}
	} else if _, e := io.Copy(h, limited); e != nil {
		return libraryEntry{}, ErrObjectReferences
	}
	n := z.Size() + 1 - limited.N
	if n != z.Size() {
		return libraryEntry{}, ErrObjectReferences
	}

	return libraryEntry{name, n, hex.EncodeToString(h.Sum(nil))}, nil
}

type appContextReader struct {
	ctx  context.Context
	from io.Reader
}

func (r *appContextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.from.Read(p)
}

func validateLedgerPaths(ctx context.Context, tx pgx.Tx, src io.Reader, id string) (libraryTotals, error) {
	// Merge-sort by the only permitted path namespace. Book marker rows are
	// emitted in the same stream to validate covers without per-book maps.
	const refs = "SELECT p,marker FROM (" +
		"SELECT 'local/'||id::text||'/' AS p,true AS marker FROM public.books WHERE book_type='local' UNION ALL " +
		"SELECT 'local/'||b.id::text||'/'||c.chapter_index::text||'.txt',false FROM public.books b JOIN public.chapters c ON c.book_id=b.id WHERE b.book_type='local' AND NOT c.is_volume" +
		") refs ORDER BY p COLLATE \"C\""
	rows, e := tx.Query(ctx, refs)
	if e != nil {
		return libraryTotals{}, ErrObjectReferences
	}
	defer rows.Close()
	sc := bufio.NewScanner(src)
	if e = inventoryHeader(sc, id); e != nil {
		return libraryTotals{}, e
	}
	var total libraryTotals
	var last string
	var cur libraryEntry
	step := func() error {
		if !sc.Scan() {
			cur = libraryEntry{}
			return sc.Err()
		}
		var e error
		cur, e = inventoryEntry(sc.Text())
		if e != nil || cur.name <= last {
			return ErrObjectReferences
		}
		last = cur.name
		total.objects++
		total.bytes += cur.size
		if total.bytes < 0 {
			return ErrObjectReferences
		}
		return nil
	}
	if e = step(); e != nil {
		return total, e
	}
	book, lastCover := "", ""
	coversBefore := func(limit string) error {
		for cur.name != "" && (limit == "" || cur.name < limit) {
			if book == "" || !strings.HasPrefix(cur.name, book+"cover.") || lastCover == book {
				return ErrObjectReferences
			}
			lastCover = book
			if e := step(); e != nil {
				return e
			}
		}
		return nil
	}
	for rows.Next() {
		var p string
		var marker bool
		if rows.Scan(&p, &marker) != nil {
			return total, ErrObjectReferences
		}
		if e = coversBefore(p); e != nil {
			return total, e
		}
		if marker {
			book = p
			continue
		}
		if cur.name != p {
			return total, ErrObjectReferences
		}
		if e = step(); e != nil {
			return total, e
		}
	}
	if rows.Err() != nil {
		return total, ErrObjectReferences
	}
	if e = coversBefore(""); e != nil {
		return total, e
	}
	return total, nil
}

func appWalkLibrary(ctx context.Context, r *os.Root, each func(libraryEntry) error) error {
	return fs.WalkDir(r.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return ErrObjectReferences
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if name == "." || name == "local" && d.IsDir() {
			return nil
		}
		if d.IsDir() {
			if suff, ok := strings.CutPrefix(name, "local/"); ok && validV2ID(suff) {
				return nil
			}
			return ErrObjectReferences
		}
		if !d.Type().IsRegular() || !v2ObjectName.MatchString(name) {
			return ErrObjectReferences
		}
		x, e := libraryDigest(ctx, r, name)
		if e != nil {
			return e
		}
		return each(x)
	})
}

func verifyLibrary(ctx context.Context, r *os.Root, src io.Reader, id string) error {
	sc := bufio.NewScanner(src)
	if e := inventoryHeader(sc, id); e != nil {
		return e
	}
	e := appWalkLibrary(ctx, r, func(actual libraryEntry) error {
		if !sc.Scan() {
			return ErrObjectReferences
		}
		want, e := inventoryEntry(sc.Text())
		if e != nil || want != actual {
			return ErrObjectReferences
		}
		return nil
	})
	if e != nil || sc.Scan() || sc.Err() != nil {
		return ErrObjectReferences
	}
	return nil
}

// SealLibrary measures an explicitly selected, stable snapshot or offline copy.
// It is not called by the default backup, nor does it create or operate NAS snapshots.
func SealLibrary(ctx context.Context, o V2Options) error {
	if !validV2ID(o.LibraryID) || !validAppBudget(o.Budget) || !outsideLibrary(o.LibraryManifest, o.Storage) {
		return ErrV2Format
	}
	lease, e := storage.V2StorageLease(o.Storage, true)
	if e != nil {
		return ErrV2Target
	}
	defer lease.Close()
	r, e := os.OpenRoot(o.Storage)
	if e != nil {
		return ErrV2Target
	}
	defer r.Close()
	return appAtomic(o.LibraryManifest, func(f *os.File) error {
		w := bufio.NewWriterSize(&appLimitedWriter{out: f, remain: o.Budget}, 64<<10)
		if _, e := fmt.Fprintln(w, inventoryMagic+"\t"+o.LibraryID); e != nil {
			return e
		}
		if e := appWalkLibrary(ctx, r, func(x libraryEntry) error { _, e := fmt.Fprintf(w, "%s\t%d\t%s\n", x.name, x.size, x.hash); return e }); e != nil {
			return e
		}
		return w.Flush()
	})
}
