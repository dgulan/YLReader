package api

import (
	"crypto/sha256"
	"sync"
	"time"
)

const browserLoginEntries = 4096

type browserLoginBudget struct {
	mu       sync.Mutex
	global   browserLoginBucket
	overflow browserLoginBucket
	accounts map[[32]byte]browserLoginBucket
	sweep    time.Time
	inflight chan struct{}
}

func consumeBrowserBudget(b browserLoginBucket, at time.Time, cap, perSecond float64) (browserLoginBucket, bool) {
	if b.at.IsZero() {
		b = browserLoginBucket{at: at, credit: cap}
	}
	if at.After(b.at) {
		b.credit = min(cap, b.credit+at.Sub(b.at).Seconds()*perSecond)
		b.at = at
	}
	if b.credit < 1 {
		return b, false
	}
	b.credit--
	return b, true
}
func (l *browserLoginBudget) enter(at time.Time) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inflight == nil {
		l.inflight = make(chan struct{}, 4)
	}
	q := l.inflight
	select {
	case q <- struct{}{}:
	default:
		return nil, false
	}
	var ok bool
	l.global, ok = consumeBrowserBudget(l.global, at, 12, 1.5)
	if !ok {
		<-q
		return nil, false
	}
	return func() { <-q }, true
}
func (l *browserLoginBudget) account(at time.Time, key string) bool {
	k := sha256.Sum256([]byte(key))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accounts == nil {
		l.accounts = make(map[[32]byte]browserLoginBucket)
	}
	if at.Sub(l.sweep) >= time.Minute {
		for k, b := range l.accounts {
			if at.Sub(b.at) >= time.Minute {
				delete(l.accounts, k)
			}
		}
		l.sweep = at
	}
	b, exists := l.accounts[k]
	var ok bool
	if !exists && len(l.accounts) >= browserLoginEntries {
		l.overflow, ok = consumeBrowserBudget(l.overflow, at, 2, 1.0/15)
		return ok
	}
	b, ok = consumeBrowserBudget(b, at, 5, 1.0/12)
	l.accounts[k] = b
	return ok
}
