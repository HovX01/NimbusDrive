package webdavgw

import (
	"sync"
	"sync/atomic"
	"time"
)

// Failed WebDAV authentication is rate-limited per client IP, mirroring the
// S3 gateway and the TOTP unlock limiter: davAuthMaxFailures failures within
// davAuthFailWindow lock the IP out for davAuthLockout. A successful
// authentication clears the counter. Locked-out requests are rejected before
// Basic auth is checked and are not counted, so an attacker cannot extend the
// lockout by hammering during it.
const (
	davAuthFailWindow  = 10 * time.Minute
	davAuthMaxFailures = 10
	davAuthLockout     = 10 * time.Minute
	davAuthSweepAt     = 10000
)

type authAttemptState struct {
	windowStart time.Time
	failures    int
	lockedUntil time.Time
}

type authLimiter struct {
	mu       sync.Mutex
	attempts map[string]*authAttemptState
	now      func() time.Time
	// tracked is a lock-free "map may be non-empty" hint. Most authenticated
	// requests have no failure state, so locked/reset can skip the mutex when
	// it is false. recordFailure stores true under mu after inserting, and
	// every deletion path stores false under mu once the map empties.
	tracked atomic.Bool
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{attempts: map[string]*authAttemptState{}, now: time.Now}
}

func (l *authLimiter) locked(ip string) (time.Duration, bool) {
	if l == nil || ip == "" || !l.tracked.Load() {
		return 0, false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.attempts[ip]
	if state == nil || state.lockedUntil.IsZero() {
		return 0, false
	}
	if !now.Before(state.lockedUntil) {
		delete(l.attempts, ip)
		if len(l.attempts) == 0 {
			l.tracked.Store(false)
		}
		return 0, false
	}
	return state.lockedUntil.Sub(now), true
}

func (l *authLimiter) recordFailure(ip string) bool {
	if l == nil || ip == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = map[string]*authAttemptState{}
	}
	now := l.now()
	state := l.attempts[ip]
	if state != nil && now.Before(state.lockedUntil) {
		return false
	}
	if state == nil || now.Sub(state.windowStart) > davAuthFailWindow {
		state = &authAttemptState{windowStart: now}
		l.attempts[ip] = state
	}
	l.tracked.Store(true)
	state.failures++
	if state.failures < davAuthMaxFailures {
		return false
	}
	state.failures = 0
	state.windowStart = now
	state.lockedUntil = now.Add(davAuthLockout)
	l.sweepLocked(now)
	return true
}

func (l *authLimiter) reset(ip string) {
	if l == nil || ip == "" || !l.tracked.Load() {
		return
	}
	l.mu.Lock()
	delete(l.attempts, ip)
	if len(l.attempts) == 0 {
		l.tracked.Store(false)
	}
	l.mu.Unlock()
}

func (l *authLimiter) sweepLocked(now time.Time) {
	if len(l.attempts) < davAuthSweepAt {
		return
	}
	for ip, state := range l.attempts {
		if !state.lockedUntil.IsZero() && !now.Before(state.lockedUntil) {
			delete(l.attempts, ip)
			continue
		}
		if state.lockedUntil.IsZero() && now.Sub(state.windowStart) > davAuthFailWindow {
			delete(l.attempts, ip)
		}
	}
	if len(l.attempts) == 0 {
		l.tracked.Store(false)
	}
}
