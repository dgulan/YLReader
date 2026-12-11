package cache

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOfflineMemoryRefreshContract(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryWithLimit(12)
	now := time.Unix(100, 0)
	m.now = func() time.Time { return now }
	set := func(key string, p []byte, ttl time.Duration) {
		t.Helper()
		if err := m.SetEX(ctx, key, p, ttl); err != nil {
			t.Fatal(err)
		}
	}
	get := func(key, want string) []byte {
		t.Helper()
		b, err := m.Get(ctx, key)
		if err != nil || string(b) != want {
			t.Fatalf("Get(%q) = %q, %v, want %q", key, b, err, want)
		}
		return b
	}
	miss := func(key string) {
		t.Helper()
		if _, err := m.Get(ctx, key); !errors.Is(err, ErrMiss) {
			t.Fatalf("Get(%q) = %v, want ErrMiss", key, err)
		}
	}
	set("a", []byte("old"), time.Second)
	set("b", []byte("bbb"), time.Hour)
	now = now.Add(2 * time.Second)
	input := []byte("new")
	set("a", input, 3*time.Second)
	input[0] = 'z'
	set("c", []byte("ccccc"), time.Hour)
	miss("b")
	got := get("a", "new")
	got[0] = 'z'
	get("a", "new")
	if m.Len() != 2 || m.UsedBytes() != 10 {
		t.Fatalf("len=%d bytes=%d", m.Len(), m.UsedBytes())
	}
	now = now.Add(4 * time.Second)
	miss("a")
	if m.Len() != 1 || m.UsedBytes() != 6 {
		t.Fatalf("expired bytes=%d len=%d", m.UsedBytes(), m.Len())
	}
	set("c", []byte("x"), time.Hour)
	get("c", "x")
	if m.UsedBytes() != 2 {
		t.Fatalf("shrunk bytes=%d", m.UsedBytes())
	}
	set("c", make([]byte, 13), time.Hour)
	miss("c")
	if m.Len() != 0 || m.UsedBytes() != 0 {
		t.Fatalf("oversized replacement retained data: %d/%d", m.Len(), m.UsedBytes())
	}
	set("empty", nil, time.Hour)
	set("empty", []byte{}, time.Hour)
	if get("empty", "") != nil || m.UsedBytes() != 5 {
		t.Fatal("empty buffer contract changed")
	}
}

func TestOfflineMemoryRefreshAllocations(t *testing.T) {
	ctx := context.Background()
	m := NewMemoryWithLimit(1 << 20)
	p := make([]byte, 4096)
	if err := m.SetEX(ctx, "chapter", p, time.Hour); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(1000, func() {
		if err := m.SetEX(ctx, "chapter", p, time.Hour); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("CACHE_ALLOC same-size 4096-byte refresh allocs/op=%.2f", allocs)
	if allocs != 0 {
		t.Errorf("CACHE_BUDGET: want zero allocations for equal-size refresh, got %.2f", allocs)
	}
}
