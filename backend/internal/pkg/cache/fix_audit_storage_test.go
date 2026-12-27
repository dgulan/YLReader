package cache

import (
	"github.com/google/uuid"
	"os"
	"testing"
	"time"
)

func TestAuditStorageP2_11AdmissionBounds(t *testing.T) {
	url := os.Getenv("AUDIT_STORAGE_REDIS_URL")
	if url == "" {
		t.Skip("isolated Valkey required")
	}
	r, e := ConfiguredRedis(url, "", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	d, s, tok := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if delay, e := r.TakeSource(t.Context(), d, s, tok, 1, 10*time.Second, time.Second); e != nil || delay != 0 {
		t.Fatal(delay, e)
	}
	delay, e := r.TakeSource(t.Context(), uuid.NewString(), s, uuid.NewString(), 1, 0, time.Second)
	if e != nil || delay <= time.Second || delay > 10*time.Second {
		t.Errorf("old policy TTL rejected %s %v", delay, e)
	}
	d = uuid.NewString()
	if delay, e := r.TakeSource(t.Context(), d, uuid.NewString(), uuid.NewString(), 1, 0, 100*time.Millisecond); e != nil || delay != 0 {
		t.Fatal(delay, e)
	}
	delay, e = r.TakeSource(t.Context(), d, uuid.NewString(), uuid.NewString(), 1, 0, 100*time.Millisecond)
	if e != nil || delay <= 100*time.Millisecond || delay > 500*time.Millisecond {
		t.Errorf("domain cooldown rejected %s %v", delay, e)
	}
}
