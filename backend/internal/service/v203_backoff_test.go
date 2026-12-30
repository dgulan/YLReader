package service

import (
	"testing"
	"time"
)

func TestLocalBookCleanupBackoff(t *testing.T) {
	if got := localBookCleanupBackoff(1, true); got != 5*time.Second {
		t.Fatalf("canceled attempt 1 = %v, want 5s", got)
	}
	if got := localBookCleanupBackoff(1, false); got != 30*time.Second {
		t.Fatalf("attempt 1 = %v, want 30s", got)
	}
	if got := localBookCleanupBackoff(2, false); got != time.Minute {
		t.Fatalf("attempt 2 = %v, want 1m", got)
	}
	if got := localBookCleanupBackoff(3, false); got != 2*time.Minute {
		t.Fatalf("attempt 3 = %v, want 2m", got)
	}
	if got := localBookCleanupBackoff(4, false); got != 5*time.Minute {
		t.Fatalf("attempt 4 = %v, want 5m", got)
	}
	if got := localBookCleanupBackoff(5, false); got != 10*time.Minute {
		t.Fatalf("attempt 5 = %v, want 10m", got)
	}
	if got := localBookCleanupBackoff(6, false); got != 15*time.Minute {
		t.Fatalf("attempt 6 = %v, want 15m", got)
	}
	if got := localBookCleanupBackoff(32767, true); got != 15*time.Minute {
		t.Fatalf("high attempt canceled = %v, want 15m cap", got)
	}
}
