package cache

import (
	"context"
	"net/netip"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// This test is wired only to the owned Compose fixture and is never among the
// tests that may infer a target from an arbitrary REDIS_ADDR.
func TestValkeyV2DockerAdmission(t *testing.T) {
	raw, proof := os.Getenv("YLREADER_ISOLATED_VALKEY_URL"), os.Getenv("YLREADER_ISOLATED_VALKEY_PROOF")
	if raw == "" && proof == "" {
		t.Skip("requires the owned isolated Compose Valkey")
	}
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "redis" || u.Port() != "6379" || len(proof) != 36 {
		t.Fatal("isolated fixture identity required")
	}
	ip, e := netip.ParseAddr(u.Hostname())
	if e != nil || !netip.MustParsePrefix("172.30.240.0/20").Contains(ip) {
		t.Fatal("fixture subnet mismatch")
	}
	r, e := ConfiguredRedis(raw, "", time.Second)
	if e != nil || r == nil {
		t.Fatal("isolated fixture client setup failed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	key := "ylreader:c-test:" + proof
	v, e := r.Get(ctx, key+":identity")
	if e != nil || string(v) != proof {
		t.Fatal("isolated Valkey fixture proof missing")
	}
	defer r.Delete(context.Background(), key+":domain", key+":dom2", key+":dom3", key+":source:meta", key+":source:leases", key+":active", key+":oom")
	if e = r.Ping(ctx); e != nil {
		t.Fatal("authenticated PING failed")
	}
	// Only this verified fixture may simulate abrupt loss of the durable marker.
	binding, e := r.Get(ctx, v2AdmissionBindingKey)
	if e != nil {
		t.Fatal("fixture app did not seed the durable binding")
	}
	if e = r.BindV2Admission(ctx, string(binding), false); e != nil {
		t.Fatal(e)
	}
	if phase := os.Getenv("YLREADER_ISOLATED_VALKEY_LEASE_PHASE"); phase != "" {
		domain, source := key+":aof-domain", key+":aof-source"
		switch phase {
		case "hold":
			if d, e := r.TakeSource(ctx, domain, source, "old-live", 1, 0, 30*time.Second); e != nil || d != 0 {
				t.Fatalf("cannot hold active starting lease: %v %v", d, e)
			}
			t.Log("actual 30-second live source lease recorded before Valkey restart")
		case "after-restart":
			if d, e := r.TakeSource(ctx, domain+":other", source, "different", 1, 0, 30*time.Second); e != nil || d <= 0 {
				t.Fatalf("AOF did not preserve the active lease/witness: %v %v", d, e)
			}
			if e := r.ReleaseSource(ctx, source, "old-live"); e != nil {
				t.Fatal(e)
			}
			if d, e := r.TakeSource(ctx, domain+":other", source, "different", 1, 0, 30*time.Second); e != nil || d != 0 {
				t.Fatalf("not admitted after controlled release: %v %v", d, e)
			}
			t.Log("actual active lease survived authenticated AOF restart; owner release reopened only this source")
		default:
			t.Fatal("unknown owned-fixture lease phase")
		}
		return
	}
	if _, e = r.Delete(ctx, v2AdmissionBindingKey); e != nil {
		t.Fatal(e)
	}
	restoreMarker := func() error {
		q, c := context.WithTimeout(context.Background(), time.Second)
		defer c()
		s, e := r.dial(q)
		if e != nil {
			return e
		}
		defer s.Close()
		if e = writeCommand(s, "SET", v2AdmissionBindingKey, string(binding)); e != nil {
			return e
		}
		line, e := readLine(bufReader(s))
		if e != nil {
			return e
		}
		if line != "+OK" {
			return errAdmission
		}
		return nil
	}
	defer func() {
		if e := restoreMarker(); e != nil {
			t.Error("fixture binding cleanup failed")
		}
	}()
	if e = r.CheckV2Admission(ctx); e == nil {
		t.Fatal("lost binding reported ready")
	}
	if _, e = r.Take(ctx, key+":lost", time.Second); e == nil {
		t.Fatal("domain admitted without binding")
	}
	if _, e = r.TakeSource(ctx, key+":lost", key+":lost-source", "lost", 1, 0, time.Second); e == nil {
		t.Fatal("source admitted without binding")
	}
	if e = r.BindV2Admission(ctx, string(binding), false); e == nil {
		t.Fatal("existing install could silently overwrite lost binding")
	}
	if e = restoreMarker(); e != nil {
		t.Fatal(e)
	}
	if e = r.CheckV2Admission(ctx); e != nil {
		t.Fatal("isolated binding restore did not reopen readiness")
	}
	t.Log("live binding loss, new admissions and existing-instance rebind failed closed")
	bad := NewRedis(r.addr, time.Second)
	if e = bad.Ping(ctx); e == nil {
		t.Fatal("no-auth client accepted")
	}
	// The durability marker survives these deletions. Only the scoped
	// synthetic fixture, authenticated and identified above, is modified.
	for _, which := range []string{"domain", "source-meta", "source-leases", "source-witness"} {
		t.Run("partial-loss-"+which, func(t *testing.T) {
			domain, source := key+":"+which+":domain", key+":"+which+":source"
			lost := domain
			if which == "domain" {
				if d, e := r.Take(ctx, domain, 5*time.Second); e != nil || d != 0 {
					t.Fatalf("setup active domain: %v %v", d, e)
				}
			} else {
				if d, e := r.TakeSource(ctx, domain, source, "original", 1, 0, 5*time.Second); e != nil || d != 0 {
					t.Fatalf("setup active source: %v %v", d, e)
				}
				if e := r.ReleaseSource(ctx, source, "stale-token"); e != nil {
					t.Fatal(e)
				}
				if d, e := r.TakeSource(ctx, domain+":other", source, "second", 1, 0, 5*time.Second); e != nil || d <= 0 {
					t.Fatalf("old token released a live lease: %v %v", d, e)
				}
				lost = source + ":" + which[len("source-"):]
			}
			if n, e := r.Delete(ctx, lost); e != nil || n != 1 {
				t.Fatalf("setup partial loss: %d %v", n, e)
			}
			if e := r.CheckV2Admission(ctx); e != nil {
				t.Fatal("binding missing before partial-state check")
			}
			if which == "domain" {
				if _, e := r.Take(ctx, domain, 5*time.Second); e == nil {
					t.Fatal("lost domain admitted")
				}
			} else if _, e := r.TakeSource(ctx, domain+":new", source, "third", 1, 0, 5*time.Second); e == nil {
				t.Fatal("lost source admitted")
			}
			if e := r.CheckV2Admission(ctx); e == nil {
				t.Fatal("corruption did not latch app readiness")
			}
			if _, e := r.Take(ctx, key+":unrelated", 5*time.Second); e == nil {
				t.Fatal("latched corruption admitted unrelated work")
			}
			if e := restoreMarker(); e != nil {
				t.Fatal(e)
			}
		})
	}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for n := 0; n < 16; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			delay, e := r.Take(ctx, key+":domain", 5*time.Second)
			if e != nil {
				t.Error(e)
			} else if delay == 0 {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if admitted.Load() != 1 {
		t.Fatalf("concurrent actual Lua admissions=%d", admitted.Load())
	}
	if d, e := r.TakeSource(ctx, key+":dom2", key+":source", "one", 1, 0, 5*time.Second); e != nil || d != 0 {
		t.Fatalf("source admission %v %v", d, e)
	}
	if d, e := r.TakeSource(ctx, key+":dom3", key+":source", "two", 1, 0, 5*time.Second); e != nil || d <= 0 {
		t.Fatalf("active source lease not enforced %v %v", d, e)
	}
	if e = r.ReleaseSource(ctx, key+":source", "one"); e != nil {
		t.Fatal("source lease release failed")
	}
	if d, e := r.TakeSource(ctx, key+":dom3", key+":source", "two", 1, 0, 5*time.Second); e != nil || d != 0 {
		t.Fatalf("post-release admission %v %v", d, e)
	}
	if d, e := r.Take(ctx, key+":active", 15*time.Second); e != nil || d != 0 {
		t.Fatal("active key not established")
	}
	setMax := func(limit string) error {
		q, c := context.WithTimeout(context.Background(), time.Second)
		defer c()
		s, e := r.dial(q)
		if e != nil {
			return e
		}
		defer s.Close()
		if e = writeCommand(s, "CONFIG", "SET", "maxmemory", limit); e != nil {
			return e
		}
		line, e := readLine(bufReader(s))
		if e != nil {
			return e
		}
		if line != "+OK" {
			return errAdmission
		}
		return nil
	}
	defer func() {
		if e := setMax("67108864"); e != nil {
			t.Error("fixture maxmemory restore failed")
		}
	}()
	if e = setMax("1"); e != nil {
		t.Fatal("could not create controlled OOM fixture")
	}
	if _, e = r.Take(ctx, key+":oom", 3*time.Second); e == nil {
		t.Fatal("admission did not fail closed under actual OOM")
	}
	if d, e := r.Take(ctx, key+":active", 15*time.Second); e == nil && d <= 0 {
		t.Fatal("existing admission lease silently widened at capacity")
	}
	t.Log("actual authenticated Valkey: parallel domain Lua, source lease and release, no unauthenticated admission, actual OOM fail closed")
}
