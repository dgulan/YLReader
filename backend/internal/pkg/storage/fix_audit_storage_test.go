package storage

import (
	"strings"
	"testing"
)

func TestAuditStorageP2_8PrefixSpaces(t *testing.T) {
	f, e := NewLocalFS(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"books/ch", " books/ch"} {
		if e = f.Put(t.Context(), k, strings.NewReader("x"), 1); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.DeletePrefix(t.Context(), " books/"); e != nil {
		t.Fatal(e)
	}
	normal, e := f.Exists(t.Context(), "books/ch")
	if e != nil {
		t.Fatal(e)
	}
	spaced, e := f.Exists(t.Context(), " books/ch")
	if e != nil {
		t.Fatal(e)
	}
	if !normal || spaced {
		t.Fatalf("delete wrong prefix normal=%v spaced=%v", normal, spaced)
	}
}
