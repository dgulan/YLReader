package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestYLB019RawTraversal(t *testing.T) {
	for _, k := range []string{"local/a/../b/0.txt", "local/a/./0.txt", "a\\b", "/a", "a\x00b", ""} {
		if e := validateKey(k); !errors.Is(e, ErrInvalidKey) {
			t.Errorf("unsafe raw key accepted: %q", k)
		}
	}
	if e := validateKey("local/a..b/0.txt"); e != nil {
		t.Fatal(e)
	}
}
func TestYLB019ConcurrentDeletePrefix(t *testing.T) {
	st, e := NewLocalFS(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 180; i++ {
		p := filepath.Join(st.Root(), "book", fmt.Sprintf("%d", i))
		if e = os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(p, "0.txt"), []byte("x"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if e := st.DeletePrefix(context.Background(), "book"); e != nil {
				t.Errorf("concurrent delete: %v", e)
			}
		}()
	}
	close(start)
	wg.Wait()
	if yes, e := st.Exists(t.Context(), "book"); e != nil || yes {
		t.Fatal("prefix remains")
	}
}
