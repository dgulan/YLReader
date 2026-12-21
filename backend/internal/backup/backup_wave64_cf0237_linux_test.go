//go:build linux

package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"yreader/backend/internal/pkg/storage"
)

var wave64RemoveFault = errors.New("synthetic remove fault")
var wave64ReleaseFault = errors.New("synthetic release status")

type wave64Scratch struct {
	storage.BackupFiles
	mode string
	temp *wave64Temp
}
type wave64Temp struct {
	storage.BackupTemp
	mode             string
	removes, retains int
}
type wave64Retained struct{ *wave64Temp }

func (s *wave64Scratch) NewTemp(ctx context.Context) (storage.BackupTemp, error) {
	p, e := s.BackupFiles.NewTemp(ctx)
	if e != nil {
		return nil, e
	}
	s.temp = &wave64Temp{BackupTemp: p, mode: s.mode}
	if s.mode == "Unavailable" {
		return s.temp, nil
	}
	return wave64Retained{s.temp}, nil
}
func (t *wave64Temp) Remove() error {
	t.removes++
	if t.mode != "Normal" {
		return wave64RemoveFault
	}
	return t.BackupTemp.Remove()
}
func (t wave64Retained) Retain() error {
	t.retains++
	if e := t.BackupTemp.(storage.RetainedBackupTemp).Retain(); e != nil {
		return e
	}
	if t.mode == "ReleaseStatus" {
		return wave64ReleaseFault
	}
	return nil
}
func wave64NativeRoot(t *testing.T) (string, storage.BackupFiles) {
	t.Helper()
	root := t.TempDir()
	f, e := storage.OpenBackupFiles(root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	return root, f
}
func TestWave64CF0237TerminalOwnership(t *testing.T) {
	const op = "40000000-0000-4000-8000-000000000064"
	reg := errors.New("synthetic registration failure")
	ctx := t.Context()
	for _, entry := range []string{"Package", "Stage"} {
		modes := []string{"Normal", "Terminal", "Unavailable", "ReleaseStatus"}
		if entry == "Stage" {
			modes = append(modes, "Unknown")
		}
		for _, mode := range modes {
			t.Run(entry+"/"+mode, func(t *testing.T) {
				root, f := wave64NativeRoot(t)
				w := &wave64Scratch{BackupFiles: f, mode: mode}
				m, parts := packageFixture(t)
				id := identityFixture(t)
				data, opt := encryptFixture(t, tarFixture(t, m, parts, nil), id)
				var got, want error
				switch entry {
				case "Package":
					opt.Descriptor.SHA256 = sha([]byte("not the package digest"))
					result, e := VerifyPackage(ctx, bytes.NewReader(data), id, opt, w)
					if result != nil {
						t.Fatal("unexpected ownership transfer")
					}
					got, want = e, ErrPackageIntegrity
				case "Stage":
					_, sf := wave64NativeRoot(t)
					p, e := VerifyPackage(ctx, bytes.NewReader(data), id, opt, sf)
					if e != nil {
						t.Fatal("source setup:", e)
					}
					defer func() {
						if e := p.Close(); e != nil {
							t.Error(e)
						}
					}()
					want = reg
					if mode == "Unknown" {
						want = storage.ErrCommitUnknown
					}
					stage, e := stageRegisteredObjects(ctx, p, w, op, func(context.Context, string) error { return want })
					if stage != nil {
						t.Fatal("unexpected ownership transfer")
					}
					got = e
				}
				q := w.temp
				if q == nil {
					t.Fatal("native temp not reached:", got)
				}
				native := q.BackupTemp.(storage.RetainedBackupTemp)
				t.Cleanup(func() { _ = native.Retain() })
				if !errors.Is(got, want) {
					t.Fatalf("original failure lost: %v", got)
				}
				_, statErr := os.Stat(filepath.Join(root, q.Reference()))
				var cleanup *CleanupFailure
				if mode == "Normal" {
					if q.removes != 1 || q.retains != 0 || !errors.Is(statErr, os.ErrNotExist) || errors.As(got, &cleanup) {
						t.Fatal("normal cleanup changed")
					}
					return
				}
				if statErr != nil {
					t.Fatal("uncertain generation not preserved:", statErr)
				}
				if mode == "Unknown" {
					var preserved *retainedGeneration
					if q.removes != 0 || q.retains != 1 || !errors.As(got, &preserved) || preserved.Reference != q.Reference() {
						t.Fatal("existing uncertain branch changed")
					}
					return
				}
				if q.removes != 1 || !errors.As(got, &cleanup) || cleanup.ScratchReference != q.Reference() {
					t.Fatal("cleanup semantics lost")
				}
				if mode == "Unavailable" {
					if q.retains != 0 || !errors.Is(got, storage.ErrCapability) {
						t.Errorf("CF0237_CAPABILITY: missing retention not reported")
					}
					return
				}
				r, e := q.Get(ctx, "package.age")
				if r != nil {
					_ = r.Close()
				}
				if q.retains != 1 || !errors.Is(e, os.ErrClosed) {
					t.Errorf("CF0237_OWNERSHIP: Retain calls=%d, retained handle remains usable", q.retains)
				}
				if mode == "ReleaseStatus" && !errors.Is(got, wave64ReleaseFault) {
					t.Errorf("CF0237_RETAIN_STATUS: release failure lost")
				}
			})
		}
	}
}
