package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadyzCoalescesConcurrentAndCachesTTL(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	now := time.Unix(10_000, 0)
	var nowMu sync.Mutex

	s := NewServer(Deps{
		DBPing: func(context.Context) error {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return nil
		},
	})
	s.readyzNow = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	const workers = 8
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			s.Readyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent readyz status=%d", rec.Code)
			}
		}()
	}
	<-started
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced DBPing call for %d concurrent requests, got %d", workers, got)
	}

	// Within 1s TTL: cached result must be reused without invoking DBPing again.
	nowMu.Lock()
	now = now.Add(500 * time.Millisecond)
	nowMu.Unlock()
	rec := httptest.NewRecorder()
	s.Readyz(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("expected cached readyz within TTL, status=%d calls=%d", rec.Code, calls.Load())
	}

	// Public authenticated entrance must still receive empty checks even when hitting cached entry.
	auth := &BrowserAuth{}
	pubReq := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	pubReq = pubReq.WithContext(context.WithValue(pubReq.Context(), browserEntranceKey{}, browserEntranceContext{
		auth: auth, origin: "https://public.example", privateProbe: false,
	}))
	pubRec := httptest.NewRecorder()
	s.Readyz(pubRec, pubReq)
	var pubBody struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(pubRec.Body.Bytes(), &pubBody); err != nil {
		t.Fatal(err)
	}
	if len(pubBody.Checks) != 0 {
		t.Fatalf("cached public /readyz leaked component checks: %+v", pubBody.Checks)
	}

	// After 1s TTL expires: next call triggers a fresh probe.
	nowMu.Lock()
	now = now.Add(600 * time.Millisecond)
	nowMu.Unlock()
	rec2 := httptest.NewRecorder()
	s.Readyz(rec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec2.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("expected fresh probe after TTL expiry, status=%d calls=%d", rec2.Code, calls.Load())
	}
}

func TestLoginBudgetSingleExternalIPCannotLockOutAdmin(t *testing.T) {
	var budget browserLoginBudget
	start := time.Unix(20_000, 0)
	const (
		publicEntrance = "https://reader.example.com"
		lanEntrance    = "https://192.168.1.10:8443"
		attackerAddr   = "203.0.113.9:43210"
		adminPublicIP  = "198.51.100.7:54321"
		adminLANIP     = "192.168.1.50:54321"
	)

	attackerAllowed, attackerDenied := 0, 0
	adminSameEntranceOK, adminSameEntranceDenied := 0, 0
	adminLANOK := 0

	// Simulate 2 hours (7200s): attacker tries bad password every 6s;
	// admin logs in every 37s (~194 times) from another IP on the same entrance,
	// and also from the LAN entrance.
	for sec := 0; sec < 7200; sec++ {
		at := start.Add(time.Duration(sec) * time.Second)
		if sec%6 == 0 {
			if ok, _ := budget.accountForPeer(at, publicEntrance, attackerAddr, "admin"); ok {
				attackerAllowed++
			} else {
				attackerDenied++
			}
		}
		if sec%37 == 18 {
			if ok, _ := budget.accountForPeer(at, publicEntrance, adminPublicIP, "admin"); ok {
				adminSameEntranceOK++
			} else {
				adminSameEntranceDenied++
			}
			if ok, _ := budget.accountForPeer(at, lanEntrance, adminLANIP, "admin"); ok {
				adminLANOK++
			}
		}
	}

	if attackerDenied == 0 {
		t.Fatalf("attacker was never throttled: allowed=%d denied=%d", attackerAllowed, attackerDenied)
	}
	if adminSameEntranceDenied != 0 || adminSameEntranceOK < 190 {
		t.Fatalf("admin locked out on same entrance by single attacker IP: ok=%d denied=%d (attacker allowed=%d denied=%d)",
			adminSameEntranceOK, adminSameEntranceDenied, attackerAllowed, attackerDenied)
	}
	if adminLANOK != adminSameEntranceOK {
		t.Fatalf("LAN entrance affected by public entrance attack: lanOK=%d want=%d", adminLANOK, adminSameEntranceOK)
	}
}
