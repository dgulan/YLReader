package cache

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestResumeMemoryExpiryAtDeadline(t *testing.T) {
	for _, name := range []string{"before", "exact", "capacity-at-exact"} {
		t.Run(name, func(t *testing.T) {
			start := time.Unix(1000, 0)
			current := start
			ctx := context.Background()
			m := NewMemoryWithLimit(4)
			m.now = func() time.Time { return current }
			if err := m.SetEX(ctx, "a", []byte("a"), time.Second); err != nil {
				t.Fatal(err)
			}
			if name == "capacity-at-exact" {
				if err := m.SetEX(ctx, "b", []byte("b"), time.Minute); err != nil {
					t.Fatal(err)
				}
				if _, err := m.Get(ctx, "a"); err != nil {
					t.Fatal(err)
				}
				current = start.Add(time.Second)
				if err := m.SetEX(ctx, "c", []byte("c"), time.Minute); err != nil {
					t.Fatal(err)
				}
				if _, err := m.Get(ctx, "b"); err != nil {
					t.Errorf("live entry evicted instead of expired MRU: %v", err)
				}
				if _, err := m.Get(ctx, "a"); !errors.Is(err, ErrMiss) {
					t.Errorf("expired entry survived deadline: %v", err)
				}
				return
			}
			if name == "before" {
				current = start.Add(time.Second - time.Nanosecond)
				if value, err := m.Get(ctx, "a"); err != nil || string(value) != "a" {
					t.Errorf("early expiry: %q %v", value, err)
				}
				return
			}
			current = start.Add(time.Second)
			if _, err := m.Get(ctx, "a"); !errors.Is(err, ErrMiss) {
				t.Errorf("entry was readable at expiry deadline: %v", err)
			}
			if m.Len() != 0 || m.UsedBytes() != 0 {
				t.Errorf("expired entry remains accounted: %d/%d", m.Len(), m.UsedBytes())
			}
		})
	}
}
