package httpserver

import (
	"net/http"
	"sync"
	"time"
)

// ipRateLimiter is a small fixed-window per-IP limiter for the
// unauthenticated login-adjacent endpoints (passkey/TOTP ceremonies,
// access-check probing, OTP send/sign-in). It bounds challenge-map growth
// and credential guessing from a single client; Telegram-side limits and
// the TOTP lockout remain the primary controls for code guessing.
type ipRateLimiter struct {
	mu     sync.Mutex
	counts map[string]*ipRateWindow
	limit  int
	window time.Duration
	now    func() time.Time
}

type ipRateWindow struct {
	start time.Time
	count int
}

const rateLimitSweepAt = 10000

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	return &ipRateLimiter{counts: map[string]*ipRateWindow{}, limit: limit, window: window, now: time.Now}
}

func (l *ipRateLimiter) allow(ip string) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts == nil {
		l.counts = map[string]*ipRateWindow{}
	}
	// Bound map growth under spam from many IPs: sweep expired windows.
	if len(l.counts) >= rateLimitSweepAt {
		for k, w := range l.counts {
			if now.Sub(w.start) >= l.window {
				delete(l.counts, k)
			}
		}
	}
	w, ok := l.counts[ip]
	if !ok || now.Sub(w.start) >= l.window {
		l.counts[ip] = &ipRateWindow{start: now, count: 1}
		return true
	}
	w.count++
	return w.count <= l.limit
}

// rateLimitMiddleware rejects requests over `limit` per `window` from one
// client IP with 429. The IP is the proxy-resolved client IP (realIP +
// IP-guard context), falling back to RemoteAddr.
func (l *ipRateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := CurrentIP(r.Context())
		if ip == "" {
			ip = clientIP(r)
		}
		if !l.allow(ip) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": map[string]string{"code": "rate_limited", "message": "too many requests — slow down and retry shortly"},
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}
