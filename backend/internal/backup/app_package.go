package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const appTableMax = (8 << 30) - 1
const appMetadataMax = 4 << 20
const inventoryName = "library-inventory"
const jobsName = "job-references"
const manifestName = "application-manifest"
const appMode = "application-only"

type appMeta struct {
	Data           v2Manifest
	Mode           string
	LibraryID      string
	LibraryObjects int64
	LibraryBytes   int64
	CreatedUTC     string
}
type appLimitedWriter struct {
	out       io.Writer
	remain    int64
	exhausted bool
}

func (w *appLimitedWriter) Write(b []byte) (int, error) {
	if int64(len(b)) > w.remain {
		w.exhausted = true
		return 0, ErrAppBudget
	}
	n, e := w.out.Write(b)
	w.remain -= int64(n)
	return n, e
}

type appCount struct{ n int64 }

func (w *appCount) Write(b []byte) (int, error) { w.n += int64(len(b)); return len(b), nil }

func outsideLibrary(p, s string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && (s == "" || p != s && !strings.HasPrefix(p, s+"/"))
}

func makeAppScratch(parent, library string) (*os.Root, func(), error) {
	if !outsideLibrary(parent, library) {
		return nil, nil, ErrV2Format
	}
	if actual, e := filepath.EvalSymlinks(parent); e != nil || actual != parent {
		return nil, nil, ErrV2Format
	}
	x, e := os.Stat(parent)
	if e != nil || !x.IsDir() || x.Mode().Perm()&0077 != 0 {
		return nil, nil, ErrV2Format
	}
	d, e := os.MkdirTemp(parent, ".app-stage-")
	if e != nil {
		return nil, nil, e
	}
	r, e := os.OpenRoot(d)
	if e != nil {
		os.Remove(d)
		return nil, nil, e
	}
	return r, func() { r.Close(); os.RemoveAll(d) }, nil
}

// Stage occupancy includes any still-resident certified inventory or
// earlier spool. Never allow a new table spool to exceed remaining budget.
func appStageRemaining(tmp *os.Root, budget int64) (int64, error) {
	dir, err := tmp.Open(".")
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > budget {
			return 0, ErrAppBudget
		}
		budget -= info.Size()
	}
	return budget, nil
}

// A prepared spool already has a known size and row count. Hash and copy it
// straight to tar so inventory/jobs do not require a second on-disk copy.
func appWritePreparedMember(ctx context.Context, tw *tar.Writer, f *os.File, name string, count, budget int64) (v2Entry, error) {
	var blank v2Entry
	info, err := f.Stat()
	if err != nil {
		return blank, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > min(appTableMax, budget) {
		return blank, ErrAppBudget
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return blank, err
	}
	if err = tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: info.Size(), Format: tar.FormatUSTAR}); err != nil {
		return blank, err
	}
	h := sha256.New()
	n, err := io.Copy(tw, io.TeeReader(&appContextReader{ctx, f}, h))
	if err != nil || n != info.Size() {
		return blank, errors.Join(ErrV2Format, err)
	}
	return v2Entry{Name: name, Size: int(n), SHA: hex.EncodeToString(h.Sum(nil)), Rows: count}, nil
}

func appWriteMember(ctx context.Context, tw *tar.Writer, tmp *os.Root, name string, budget int64, write func(io.Writer) (int64, error)) (out v2Entry, err error) {
	budget, e := appStageRemaining(tmp, budget)
	if e != nil {
		return out, e
	}
	f, e := tmp.OpenFile("current", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		return out, e
	}
	defer func() {
		err = errors.Join(err, f.Close(), tmp.Remove("current"))
	}()
	h := sha256.New()
	c := &appCount{}
	lim := &appLimitedWriter{out: io.MultiWriter(f, h, c), remain: min(appTableMax, budget)}
	count, e := write(lim)
	if lim.exhausted {
		return out, ErrAppBudget
	}
	if e != nil {
		return out, e
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return out, e
	}
	if e = tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: c.n, Format: tar.FormatUSTAR}); e != nil {
		return out, e
	}
	if n, e := io.Copy(tw, &appContextReader{ctx, f}); e != nil || n != c.n {
		return out, errors.Join(ErrV2Format, e)
	}
	return v2Entry{Name: name, Size: int(c.n), SHA: hex.EncodeToString(h.Sum(nil)), Rows: count}, nil
}

func appJobs(f io.Reader) (int64, map[string]int64, error) {
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 128), 128)
	var n int64
	counts := map[string]int64{}
	last := ""
	for sc.Scan() {
		path, status, ok := strings.Cut(sc.Text(), "\t")
		if !ok || !validV2ID(path) || !slices.Contains(v2States, status) || path <= last {
			return 0, nil, ErrV2Format
		}
		last = path
		n++
		counts[status]++
	}
	return n, counts, sc.Err()
}

func appReadPackage(ctx context.Context, raw io.Reader, keyfile string, budget int64, tmp *os.Root, keep bool) (appMeta, V2Report, error) {
	fail := func(e error) (appMeta, V2Report, error) { return appMeta{}, V2Report{}, e }
	k, e := v2AEAD(ctx, keyfile)
	if e != nil {
		return fail(e)
	}
	hash := sha256.New()
	c := &appCount{}
	s, e := newAppReader(ctx, io.TeeReader(raw, io.MultiWriter(hash, c)), k, budget)
	if e != nil {
		return fail(e)
	}
	tr := tar.NewReader(s)
	entries := make([]v2Entry, 0, len(v2Tables)+2)
	next := func(name string, max int) (*tar.Header, error) {
		f, e := tr.Next()
		if e != nil {
			return nil, e
		}
		if !v2Header(f, name, max) {
			return nil, ErrV2Format
		}
		return f, nil
	}
	copySection := func(name, disk string, record bool) error {
		hd, e := next(name, appTableMax)
		if e != nil {
			return e
		}
		h := sha256.New()
		var w io.Writer = h
		var f *os.File
		if record {
			f, e = tmp.OpenFile(disk, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return e
			}
			defer f.Close()
			w = io.MultiWriter(h, f)
		}
		n, e := io.Copy(w, tr)
		if e != nil {
			return e
		}
		if n != hd.Size {
			return ErrV2Format
		}
		if f != nil {
			if e = f.Close(); e != nil {
				return e
			}
		}
		entries = append(entries, v2Entry{Name: name, Size: int(n), SHA: hex.EncodeToString(h.Sum(nil))})
		return nil
	}
	for _, t := range v2Tables {
		if e = copySection("db/"+t.name, t.name, keep); e != nil {
			return fail(appStep("archive table "+t.name, e))
		}
	}
	for _, n := range []string{inventoryName, jobsName} {
		if e = copySection(n, n, true); e != nil {
			return fail(appStep("archive "+n, e))
		}
	}
	if _, e = next(manifestName, appMetadataMax); e != nil {
		return fail(e)
	}
	b, e := io.ReadAll(tr)
	if e != nil {
		return fail(e)
	}
	var m appMeta
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil {
		return fail(ErrV2Format)
	}
	canon, e := json.Marshal(m)
	if e != nil || !bytes.Equal(canon, b) {
		return fail(ErrV2Format)
	}
	if _, e = tr.Next(); e != io.EOF {
		return fail(ErrV2Format)
	}
	var tail [1]byte
	if n, e := s.Read(tail[:]); n != 0 || e != io.EOF || !s.final {
		return fail(ErrV2Auth)
	}
	if e = appValidMeta(m, entries, tmp); e != nil {
		return fail(appStep("archive manifest identity", e))
	}
	counts := map[string]int64{}
	for _, a := range m.Data.Entries[:len(v2Tables)] {
		counts[strings.TrimPrefix(a.Name, "db/")] = a.Rows
	}
	return m, V2Report{Mode: appMode, Format: 2, LibraryID: m.LibraryID, LibraryManifestSHA256: m.Data.Entries[len(v2Tables)].SHA, LibraryObjects: m.LibraryObjects, LibraryBytes: m.LibraryBytes,
		CreatedUTC: m.CreatedUTC, ArchivedBytes: c.n, ArchiveSHA256: hex.EncodeToString(hash.Sum(nil)), ManifestSHA256: v2Hash(b),
		SourceInstance: m.Data.Instance, Counts: counts, Excluded: m.Data.Excluded, Jobs: m.Data.Jobs}, nil
}

func appValidMeta(m appMeta, actual []v2Entry, tmp *os.Root) error {
	p := m.Data
	if m.Mode != appMode || p.Version != 2 || p.Family != "ylreader-v2" || !validV2ID(p.Instance) || !validV2ID(m.LibraryID) ||
		!v2HexHash(p.Catalog) || !v2HexHash(p.Ledger) || len(p.JobReferences) != 0 || len(actual) != len(p.Entries) ||
		len(p.Sequences) != len(v2Sequences) || len(p.Excluded) != len(v2Excluded) || len(p.Jobs) > len(v2States) {
		return ErrV2Format
	}
	if _, e := time.Parse(time.RFC3339, m.CreatedUTC); e != nil {
		return ErrV2Format
	}
	for i, x := range actual {
		a := p.Entries[i]
		if a.Name != x.Name || a.Size != x.Size || a.SHA != x.SHA || a.Rows < 0 {
			return ErrV2Format
		}
	}
	for _, s := range v2Sequences {
		if p.Sequences[s] <= 0 {
			return ErrV2Format
		}
	}
	for _, s := range v2Excluded {
		n, ok := p.Excluded[s]
		if !ok || n < 0 {
			return ErrV2Format
		}
	}
	for i, h := range p.HeaderKeys {
		if !kidName.MatchString(h) || i > 0 && p.HeaderKeys[i-1] >= h {
			return ErrV2Format
		}
	}
	f, e := tmp.Open(jobsName)
	if e != nil {
		return e
	}
	defer f.Close()
	n, c, e := appJobs(f)
	if e != nil || n != p.Excluded["jobs"] || n != p.Entries[len(v2Tables)+1].Rows || len(c) != len(p.Jobs) {
		return ErrV2Format
	}
	for k, v := range c {
		if p.Jobs[k] != v {
			return ErrV2Format
		}
	}
	f, e = tmp.Open(inventoryName)
	if e != nil {
		return e
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if e = inventoryHeader(sc, m.LibraryID); e != nil {
		return e
	}
	var total libraryTotals
	last := ""
	for sc.Scan() {
		x, e := inventoryEntry(sc.Text())
		if e != nil || x.name <= last {
			return ErrObjectReferences
		}
		last = x.name
		total.objects++
		total.bytes += x.size
		if total.bytes < 0 {
			return ErrObjectReferences
		}
	}
	if sc.Err() != nil || total.objects != m.LibraryObjects || total.bytes != m.LibraryBytes || total.objects != p.Entries[len(v2Tables)].Rows {
		return ErrObjectReferences
	}
	return nil
}
