package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"
	"yreader/backend/internal/pkg/storage"
)

const (
	v2ArchiveDomain = "YLREADER-V2-BACKUP-1\n"
	v2MaxBytes      = 128 << 20
	v2ManifestMax   = 8 << 20
	v2MaxEntries    = 50000
)

var (
	ErrV2Auth    = errors.New("v2 backup authentication failed")
	ErrV2Format  = errors.New("v2 backup format, inventory or budget rejected")
	ErrV2Target  = errors.New("v2 backup target is not the confirmed compatible isolated instance")
	ErrV2Pending             = errors.New("v2 restore did not confirm completion; inspect the pending isolated target, never reset its marker")
	ErrPendingStorageCleanup = errors.New("pending local book file cleanup exists; allow background cleanup to finish before taking a fresh library snapshot and backup")
	v2ObjectName = regexp.MustCompile(`^local/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/([0-9]+\.txt|cover\.(jpg|jpeg|png|gif|webp|avif|bmp|ico))$`)
)

type v2Entry struct {
	Name string `json:"name"`
	Size int    `json:"size"`
	SHA  string `json:"sha256"`
	Rows int64  `json:"rows,omitempty"`
}

type v2Manifest struct {
	Family        string           `json:"family"`
	Version       int              `json:"version"`
	Instance      string           `json:"source_instance"`
	Ledger        string           `json:"ledger_sha256"`
	Catalog       string           `json:"catalog_sha256"`
	Sequences     map[string]int64 `json:"next_sequence"`
	Excluded      map[string]int64 `json:"excluded_counts"`
	Jobs          map[string]int64 `json:"jobs_excluded_by_status"`
	JobReferences []v2JobRef       `json:"non_replayed_job_references"`
	HeaderKeys    []string         `json:"required_header_key_ids"`
	Entries       []v2Entry        `json:"entries"`
}

type V2Report struct {
	Mode                  string           `json:"mode,omitempty"`
	Format                int              `json:"format,omitempty"`
	LibraryManifestSHA256 string           `json:"library_inventory_sha256,omitempty"`
	LibraryID             string           `json:"library_snapshot,omitempty"`
	LibraryObjects        int64            `json:"library_objects_required,omitempty"`
	LibraryBytes          int64            `json:"library_bytes_not_archived,omitempty"`
	ArchivedBytes         int64            `json:"archive_bytes,omitempty"`
	CreatedUTC            string           `json:"created_utc,omitempty"`
	Operation             string           `json:"operation"`
	ArchiveSHA256         string           `json:"archive_sha256"`
	ManifestSHA256        string           `json:"manifest_sha256"`
	SourceInstance        string           `json:"source_instance"`
	TargetInstance        string           `json:"target_instance,omitempty"`
	Counts                map[string]int64 `json:"restorable_table_rows"`
	Objects               int              `json:"objects"`
	Excluded              map[string]int64 `json:"excluded_counts"`
	Jobs                  map[string]int64 `json:"jobs_excluded_by_status"`
	JobReferences         []v2JobRef       `json:"non_replayed_job_references"`
}

type v2Payload struct {
	meta       v2Manifest
	data       map[string][]byte
	report     V2Report
	size       int
	stage      *os.Root
	storeTable func(v2Table, string) (v2Entry, error)
	storeJobs  func() error
}

func validV2ID(id string) bool {
	p, e := uuid.Parse(id)
	return e == nil && p != uuid.Nil && p.String() == id
}
func v2Hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type v2Buffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *v2Buffer) Len() int      { return b.buffer.Len() }
func (b *v2Buffer) Bytes() []byte { return b.buffer.Bytes() }
func (b *v2Buffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, ErrV2Format
	}
	return b.buffer.Write(p)
}
func (p *v2Payload) install(name string, data []byte, rows int64) error {
	if _, ok := p.data[name]; ok || len(data) > v2MaxBytes-p.size || len(p.data) >= v2MaxEntries {
		return ErrV2Format
	}
	p.data[name] = data
	p.size += len(data)
	p.meta.Entries = append(p.meta.Entries, v2Entry{Name: name, Size: len(data), SHA: v2Hash(data), Rows: rows})
	return nil
}

// The operator supplies a distinct randomly generated 256-bit archive key;
// AEAD authenticates the entire archive before parsing, not just its checksum.
// No password KDF ambiguity and no key material inside the archive or report.
func v2AEAD(ctx context.Context, keyFile string) (cipher.AEAD, error) {
	key, e := storage.ReadBackupSecret(ctx, keyFile, 32)
	if e != nil || len(key) != 32 {
		return nil, ErrV2Auth
	}
	defer clear(key)
	b, e := aes.NewCipher(key)
	if e != nil {
		return nil, ErrV2Auth
	}
	return cipher.NewGCMWithRandomNonce(b)
}

func v2TarWrite(w *tar.Writer, name string, data []byte) error {
	if e := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600, Size: int64(len(data)), Format: tar.FormatUSTAR}); e != nil {
		return e
	}
	_, e := w.Write(data)
	return e
}

func (p *v2Payload) reportFor(raw, manifest []byte) V2Report {
	r := V2Report{ArchiveSHA256: v2Hash(raw), ManifestSHA256: v2Hash(manifest), SourceInstance: p.meta.Instance, Counts: map[string]int64{}, Excluded: p.meta.Excluded, Jobs: p.meta.Jobs, JobReferences: p.meta.JobReferences}
	for _, a := range p.meta.Entries {
		if strings.HasPrefix(a.Name, "db/") {
			r.Counts[strings.TrimPrefix(a.Name, "db/")] = a.Rows
		} else {
			r.Objects++
		}
	}
	return r
}

func (p *v2Payload) write(ctx context.Context, path, keyfile string) (V2Report, error) {
	key, e := v2AEAD(ctx, keyfile)
	if e != nil {
		return V2Report{}, e
	}
	sort.Slice(p.meta.Entries, func(i, j int) bool { return p.meta.Entries[i].Name < p.meta.Entries[j].Name })
	m, e := json.Marshal(p.meta)
	if e != nil || len(m) > v2ManifestMax {
		return V2Report{}, ErrV2Format
	}
	buf := &v2Buffer{limit: v2MaxBytes}
	w := tar.NewWriter(buf)
	if e = v2TarWrite(w, "manifest.json", m); e != nil {
		return V2Report{}, e
	}
	for _, a := range p.meta.Entries {
		if e = ctx.Err(); e != nil {
			return V2Report{}, e
		}
		if e = v2TarWrite(w, a.Name, p.data[a.Name]); e != nil {
			return V2Report{}, e
		}
	}
	if e = w.Close(); e != nil {
		return V2Report{}, e
	}
	raw := key.Seal([]byte(v2ArchiveDomain), nil, buf.Bytes(), []byte(v2ArchiveDomain))
	defer clear(buf.Bytes())
	if e = v2WriteAtomic(path, raw); e != nil {
		return V2Report{}, e
	}
	r := p.reportFor(raw, m)
	r.Operation = "backup"
	return r, nil
}

// No replacement: a failed or later attempt cannot overwrite an older good
// package. Temp and final link use the same private directory and inode.
func v2WriteAtomic(path string, raw []byte) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ErrV2Format
	}
	dir := filepath.Dir(path)
	r, e := os.OpenRoot(dir)
	if e != nil {
		return ErrV2Format
	}
	defer r.Close()
	st, e := r.Stat(".")
	if e != nil || st.Mode().Perm()&0077 != 0 {
		return ErrV2Format
	}
	if dest, e := filepath.EvalSymlinks(dir); e != nil || dest != dir {
		return ErrV2Format
	}
	name := ".v2-backup-" + uuid.NewString()
	f, e := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer r.Remove(name)
	if _, e = f.Write(raw); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return errors.Join(e, closeErr)
	}
	if e = r.Link(name, filepath.Base(path)); e != nil {
		return e
	}
	df, e := r.Open(".")
	if e != nil {
		return e
	}
	defer df.Close()
	return df.Sync()
}

func v2ReadPackage(ctx context.Context, path, keyfile string) (*v2Payload, error) {
	k, e := v2AEAD(ctx, keyfile)
	if e != nil {
		return nil, e
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrV2Format
	}
	files, e := storage.OpenBackupFiles(filepath.Dir(path))
	if e != nil {
		return nil, ErrV2Auth
	}
	defer files.Close()
	f, e := files.Get(ctx, filepath.Base(path))
	if e != nil {
		return nil, ErrV2Auth
	}
	defer f.Close()
	ciphertext, e := io.ReadAll(io.LimitReader(f, v2MaxBytes+257))
	if len(ciphertext) > v2MaxBytes+256 {
		return nil, ErrV2Format
	}
	if e != nil || !bytes.HasPrefix(ciphertext, []byte(v2ArchiveDomain)) {
		return nil, ErrV2Auth
	}
	plain, e := k.Open(nil, nil, ciphertext[len(v2ArchiveDomain):], []byte(v2ArchiveDomain))
	if e != nil {
		return nil, ErrV2Auth
	}
	if len(plain) > v2MaxBytes {
		clear(plain)
		return nil, ErrV2Format
	}
	p, e := v2ParseTar(plain, ciphertext)
	clear(plain)
	return p, e
}

func v2ParseTar(plain, raw []byte) (*v2Payload, error) {
	src := bytes.NewReader(plain)
	reader := tar.NewReader(src)
	f, e := reader.Next()
	if e != nil || !v2Header(f, "manifest.json", v2ManifestMax) || f.Size == 0 {
		return nil, ErrV2Format
	}
	m, e := io.ReadAll(reader)
	if e != nil {
		return nil, ErrV2Format
	}
	p := &v2Payload{data: map[string][]byte{}}
	j := json.NewDecoder(bytes.NewReader(m))
	j.DisallowUnknownFields()
	if e = j.Decode(&p.meta); e != nil || p.meta.Family != "ylreader-v2" || p.meta.Version != 1 || !validV2ID(p.meta.Instance) || len(p.meta.Entries) > v2MaxEntries {
		return nil, ErrV2Format
	}
	canonical, e := json.Marshal(p.meta)
	if e != nil || !bytes.Equal(canonical, m) || !v2ValidManifest(p.meta) {
		return nil, ErrV2Format
	}
	for _, a := range p.meta.Entries {
		f, e = reader.Next()
		if e != nil || !v2Header(f, a.Name, v2MaxBytes) || f.Size != int64(a.Size) || a.Size > v2MaxBytes-p.size {
			return nil, ErrV2Format
		}
		data, e := io.ReadAll(reader)
		if e != nil || len(data) != a.Size || v2Hash(data) != a.SHA {
			return nil, ErrV2Format
		}
		p.data[a.Name] = data
		p.size += len(data)
	}
	if _, e = reader.Next(); e != io.EOF || src.Len() != 0 {
		return nil, ErrV2Format
	}
	p.report = p.reportFor(raw, m)
	return p, nil
}

func v2Header(f *tar.Header, name string, max int) bool {
	return f != nil && f.Format == tar.FormatUSTAR && f.Typeflag == tar.TypeReg && f.Name == name && f.Mode == 0600 && f.Linkname == "" && len(f.PAXRecords) == 0 && f.Size >= 0 && f.Size <= int64(max)
}

func V2Inspect(ctx context.Context, path, keyfile string) (V2Report, error) {
	p, e := v2ReadPackage(ctx, path, keyfile)
	if e != nil {
		return V2Report{}, e
	}
	p.clearData()
	r := p.report
	r.Operation = "inspect"
	return r, nil
}
func (p *v2Payload) clearData() {
	for _, v := range p.data {
		clear(v)
	}
}
