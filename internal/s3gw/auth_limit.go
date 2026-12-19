package s3gw

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Failed S3 authentication is rate-limited per client IP, mirroring the
// TOTP unlock limiter in internal/app: authMaxFailures failures within
// authFailWindow lock the IP out for authLockout. A successful authentication
// clears the counter. Locked-out requests are rejected before SigV4
// verification and are not logged (or counted), so an attacker hammering
// during lockout cannot flood the log either.
const (
	authFailWindow  = 10 * time.Minute
	authMaxFailures = 10
	authLockout     = 10 * time.Minute

	// authLimiterSweepAt bounds the in-memory map: once this many IPs are
	// tracked, expired entries are pruned on the next lockout trigger.
	authLimiterSweepAt = 10000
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
	// tracked is a lock-free "map may be non-empty" hint so the common
	// authenticated request can skip the mutex in locked/reset. Entries are
	// only added via recordFailure and removed under mu, which keeps the hint
	// conservative enough to never hide a live lockout.
	tracked atomic.Bool
}

func newAuthLimiter() *authLimiter {
	return &authLimiter{attempts: make(map[string]*authAttemptState), now: time.Now}
}

// locked reports whether ip is currently locked out and, if so, for how long.
func (l *authLimiter) locked(ip string) (time.Duration, bool) {
	if l == nil || ip == "" || !l.tracked.Load() {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.attempts[ip]
	if st == nil {
		return 0, false
	}
	now := l.now()
	if now.Before(st.lockedUntil) {
		return st.lockedUntil.Sub(now), true
	}
	return 0, false
}

// recordFailure records one failed authentication for ip and reports whether
// this failure triggered a lockout. Failures recorded while already locked
// (possible when concurrent requests raced past the locked check) neither
// extend the lock nor re-trigger it.
func (l *authLimiter) recordFailure(ip string) bool {
	if l == nil || ip == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attempts == nil {
		l.attempts = make(map[string]*authAttemptState)
	}
	now := l.now()
	st := l.attempts[ip]
	if st != nil && now.Before(st.lockedUntil) {
		return false
	}
	if st == nil || now.Sub(st.windowStart) > authFailWindow {
		st = &authAttemptState{windowStart: now}
		l.attempts[ip] = st
	}
	l.tracked.Store(true)
	st.failures++
	if st.failures < authMaxFailures {
		return false
	}
	st.failures = 0
	st.windowStart = now
	st.lockedUntil = now.Add(authLockout)
	if len(l.attempts) >= authLimiterSweepAt {
		l.sweepExpired(now)
	}
	return true
}

// reset clears any failure/lockout state for ip after a successful auth.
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

func (l *authLimiter) sweepExpired(now time.Time) {
	for ip, st := range l.attempts {
		if st.failures == 0 && !now.Before(st.lockedUntil) && now.Sub(st.windowStart) > authFailWindow {
			delete(l.attempts, ip)
		}
	}
	if len(l.attempts) == 0 {
		l.tracked.Store(false)
	}
}

// authFailureReason classifies a verifySigV4Credentials error into the S3
// error code returned to the client, a stable log reason, and whether the
// failure counts toward the lockout. Non-auth errors (e.g. spooling a
// request body failing) are logged but not counted.
func authFailureReason(err error) (code, reason string, counted bool) {
	switch {
	case errors.Is(err, errInvalidKey):
		return codeInvalidAccessKey, "InvalidAccessKeyId", true
	case errors.Is(err, errBadSignature):
		return codeSignatureMismatch, "SignatureDoesNotMatch", true
	case errors.Is(err, errNoAuth):
		return codeAccessDenied, "missing-auth", true
	case errors.Is(err, errMalformedAuth):
		return codeAccessDenied, "malformed-auth", true
	case errors.Is(err, errStaleDate):
		return codeAccessDenied, "expired-auth", true
	default:
		return codeAccessDenied, "auth-error", false
	}
}

// presentedAccessKey extracts the (unverified) access key id a request
// claims, from the Authorization header or a presigned URL, for logging and
// lockout alerts only. It is never trusted for authentication.
func presentedAccessKey(r *http.Request) string {
	cred := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "AWS4-HMAC-SHA256 ") {
		for _, part := range strings.Split(strings.TrimPrefix(h, "AWS4-HMAC-SHA256 "), ",") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(part, "Credential=") {
				cred = strings.TrimPrefix(part, "Credential=")
				break
			}
		}
	}
	if cred == "" {
		cred = r.URL.Query().Get("X-Amz-Credential")
	}
	key, _, _ := strings.Cut(cred, "/")
	return truncateForLog(key, 32)
}

func truncateForLog(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

// notifyAuthLockout logs the lockout and alerts the owner over Telegram
// (via the IP Guard notifier) with the offending IP. It runs in the
// background so a slow Telegram send never delays the response.
func (s *Server) notifyAuthLockout(ip, reason, presented string, r *http.Request) {
	path := truncateForLog(r.Method+" "+r.URL.Path, 256)
	log.Printf("s3 auth lockout ip=%s failures=%d window=%s locked_for=%s reason=%s presented_key=%s path=%s",
		ip, authMaxFailures, authFailWindow, authLockout, reason, presented, path)
	if s.svc == nil || s.svc.IPGuard == nil || s.svc.IPGuard.Notify == nil {
		return
	}
	text := formatAuthLockoutAlert(ip, reason, presented, path, r.UserAgent())
	guard := s.svc.IPGuard
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := guard.NotifyNow(ctx, text); err != nil {
			log.Printf("s3 auth lockout: telegram alert for %s failed: %v", ip, err)
		}
	}()
}

func formatAuthLockoutAlert(ip, reason, presented, path, userAgent string) string {
	if presented == "" {
		presented = "-"
	}
	if userAgent == "" {
		userAgent = "-"
	}
	var b strings.Builder
	b.WriteString("🛡️ Nimbus S3 gateway — IP temporarily locked out\n\n")
	fmt.Fprintf(&b, "IP: %s\n", ip)
	fmt.Fprintf(&b, "Failed S3 auth attempts: %d within %s\n", authMaxFailures, authFailWindow)
	fmt.Fprintf(&b, "Locked out for: %s\n", authLockout)
	fmt.Fprintf(&b, "Last failure reason: %s\n", reason)
	fmt.Fprintf(&b, "Presented access key: %s\n", presented)
	fmt.Fprintf(&b, "Path: %s\n", path)
	fmt.Fprintf(&b, "User-Agent: %s\n", truncateForLog(userAgent, 256))
	fmt.Fprintf(&b, "Time: %s UTC\n\n", time.Now().UTC().Format("2006-01-02 15:04:05"))
	b.WriteString("If this is you (e.g. a misconfigured S3/backup client, or its clock is wrong): fix its credentials/clock — the lockout expires on its own. Successful auth clears the counter sooner.\n")
	b.WriteString("If this is not you: block this IP in Nimbus Settings → Security (or NIMBUS_IP_BLOCKLIST) and rotate the S3 credentials if the presented access key is a real one.")
	return b.String()
}
