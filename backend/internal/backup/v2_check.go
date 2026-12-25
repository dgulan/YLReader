package backup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"yreader/backend/internal/pkg/storage"
)

type LibraryCheckIssue struct {
	Path     string `json:"path"`
	Category string `json:"category"`
}
type LibraryCheckReport struct {
	OK        bool                `json:"ok"`
	Issues    []LibraryCheckIssue `json:"issues"`
	Truncated bool                `json:"truncated,omitempty"`
}

// CheckLibrary is a read-only diagnostic of the local object namespace, not
func CheckLibrary(ctx context.Context, storageDir string) (LibraryCheckReport, error) {
	report := LibraryCheckReport{OK: true, Issues: []LibraryCheckIssue{}}
	if ctx.Err() != nil {
		return report, ErrV2Target
	}
	lease, e := storage.V2StorageLease(storageDir, false)
	if e != nil {
		return report, ErrV2Target
	}
	defer lease.Close()
	r, e := os.OpenRoot(storageDir)
	if e != nil {
		return report, ErrV2Target
	}
	defer r.Close()
	a, e := lease.Stat()
	b, err := r.Stat(".")
	if e != nil || err != nil || !os.SameFile(a, b) {
		return report, ErrV2Target
	}
	issue := func(name, category string) error {
		report.OK = false
		if !fs.ValidPath(name) || !utf8.ValidString(name) {
			name = "local/<invalid-name>"
		}
		if len(report.Issues) == 256 {
			report.Truncated = true
			return fs.SkipAll
		}
		report.Issues = append(report.Issues, LibraryCheckIssue{name, category})
		return nil
	}
	local, e := r.Lstat("local")
	if os.IsNotExist(e) {
		return report, nil
	}
	if e != nil {
		return report, ErrV2Target
	}
	if !local.IsDir() {
		_ = issue("local", "non_regular_or_symlink")
		return report, nil
	}
	e = fs.WalkDir(r.FS(), "local", func(name string, d fs.DirEntry, e error) error {
		if e != nil || ctx.Err() != nil {
			return ErrV2Target
		}
		if name == "local" {
			return nil
		}
		if d.IsDir() {
			if suff, ok := strings.CutPrefix(name, "local/"); !ok || !validV2ID(suff) {
				return issue(name, "unexpected_directory")
			}
			return nil
		}
		st, e := r.Lstat(name)
		if e != nil {
			return ErrV2Target
		}
		if !st.Mode().IsRegular() {
			return issue(name, "non_regular_or_symlink")
		}
		if !v2ObjectName.MatchString(name) {
			if validV2ID(strings.TrimPrefix(path.Dir(name), "local/")) && strings.HasPrefix(path.Base(name), "cover.") {
				return issue(name, "unsupported_cover_extension")
			}
			return issue(name, "invalid_object_name")
		}
		text := strings.HasSuffix(name, ".txt")
		max := int64(maxChapterFile)
		if !text {
			max = maxCoverFile
			if st.Size() == 0 {
				return issue(name, "zero_byte_cover")
			}
		}
		if st.Size() < 0 || st.Size() > max {
			return issue(name, "oversized_object")
		}
		if !text {
			return nil
		}
		if _, e := libraryDigestChecked(ctx, r, name); errors.Is(e, errInvalidLibraryUTF8) {
			return issue(name, "invalid_utf8_chapter")
		} else if e != nil {
			return ErrV2Target
		}
		return nil
	})
	if e != nil {
		return report, ErrV2Target
	}
	return report, nil
}
