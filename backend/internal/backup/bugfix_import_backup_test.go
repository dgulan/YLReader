package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const batch1ID = "12ce50f3-c9e0-4bde-8e67-056cc56cf384"
const batch1Book = "local/10000000-0000-4000-8000-000000000001/"
const batch1EmptySHA = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestYLB003EmptyChapterSeal(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, "store")
	if e := os.MkdirAll(filepath.Join(root, batch1Book), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, batch1Book, "0.txt"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	o := V2Options{Storage: root, LibraryID: batch1ID, LibraryManifest: filepath.Join(dir, "inventory"), Budget: DefaultAppBudget}
	if e := SealLibrary(context.Background(), o); e != nil {
		t.Fatal(e)
	}
	x, e := inventoryEntry(batch1Book + "0.txt\t0\t" + batch1EmptySHA)
	if e != nil || x.size != 0 {
		t.Fatalf("empty inventory rejected: %v", e)
	}
	if _, e = inventoryEntry(batch1Book + "cover.png\t0\t" + batch1EmptySHA); !errors.Is(e, ErrObjectReferences) {
		t.Fatalf("empty cover accepted: %v", e)
	}
}
func TestYLB021HeaderKeyCategory(t *testing.T) {
	if e := appStageErr(ErrHeaderKey); !errors.Is(e, ErrHeaderKey) {
		t.Fatalf("incorrect category: %v", e)
	}
}

func TestYLB003AndHistoricalLibraryCheck(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, "store")
	book := filepath.Join(root, batch1Book)
	if e := os.MkdirAll(book, 0700); e != nil {
		t.Fatal(e)
	}
	files := map[string][]byte{"0.txt": {}, "1.txt": {0xff}, "cover.svg": []byte("<svg/>"), "cover.png": {}, "other.bin": []byte("keep")}
	for name, body := range files {
		if e := os.WriteFile(filepath.Join(book, name), body, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Mkdir(filepath.Join(book, "nested"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("/nonexistent", filepath.Join(book, "2.txt")); e != nil {
		t.Fatal(e)
	}
	oversized := filepath.Join(book, "3.txt")
	f, e := os.Create(oversized)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(maxChapterFile + 1); e != nil {
		t.Fatal(e)
	}
	f.Close()
	report, e := CheckLibrary(t.Context(), root)
	if e != nil || report.OK || report.Truncated {
		t.Fatalf("diagnostic result: %+v %v", report, e)
	}
	want := map[string]string{"1.txt": "invalid_utf8_chapter", "cover.svg": "unsupported_cover_extension", "cover.png": "zero_byte_cover", "other.bin": "invalid_object_name", "nested": "unexpected_directory", "2.txt": "non_regular_or_symlink", "3.txt": "oversized_object"}
	if len(report.Issues) != len(want) {
		t.Fatalf("issues %v", report.Issues)
	}
	for _, issue := range report.Issues {
		if issue.Path != batch1Book+filepath.Base(issue.Path) || want[filepath.Base(issue.Path)] != issue.Category {
			t.Fatalf("wrong issue: %+v", issue)
		}
	}
	for name, b := range files {
		raw, e := os.ReadFile(filepath.Join(book, name))
		if e != nil || string(raw) != string(b) {
			t.Fatal("diagnostic changed file")
		}
	}
	if e := SealLibrary(t.Context(), V2Options{Storage: root, LibraryID: batch1ID, LibraryManifest: filepath.Join(dir, "rejected"), Budget: DefaultAppBudget}); !errors.Is(e, ErrObjectReferences) {
		t.Fatalf("seal did not remain fail closed: %v", e)
	}
	if _, e := os.Stat(filepath.Join(dir, "rejected")); !os.IsNotExist(e) {
		t.Fatal("rejected manifest published")
	}
	link := filepath.Join(dir, "alias")
	if e := os.Symlink(root, link); e != nil {
		t.Fatal(e)
	}
	if _, e := CheckLibrary(t.Context(), link); e == nil {
		t.Fatal("symlink root accepted")
	}
}
