package s3gw

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/app"
)

func TestAuthLimiterLockoutWindowAndReset(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	l := &authLimiter{attempts: map[string]*authAttemptState{}, now: func() time.Time { return now }}

	// One short of the threshold: not locked.
	for i := 0; i < authMaxFailures-1; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatalf("failure %d triggered lockout early", i+1)
		}
	}
	if _, locked := l.locked("1.2.3.4"); locked {
		t.Fatal("locked before threshold")
	}
	if _, locked := l.locked("5.6.7.8"); locked {
		t.Fatal("different ip locked")
	}

	// The threshold failure locks this IP only.
	if !l.recordFailure("1.2.3.4") {
		t.Fatal("threshold failure did not trigger lockout")
	}
	retry, locked := l.locked("1.2.3.4")
	if !locked {
		t.Fatal("ip not locked after threshold")
	}
	if retry <= authLockout-time.Minute || retry > authLockout {
		t.Fatalf("retry after = %v, want ~%v", retry, authLockout)
	}
	if _, locked := l.locked("5.6.7.8"); locked {
		t.Fatal("different ip locked by another ip's failures")
	}

	// Failures recorded while locked (concurrent races) do not extend it.
	if l.recordFailure("1.2.3.4") {
		t.Fatal("failure during lockout re-triggered lockout")
	}
	if retry2, _ := l.locked("1.2.3.4"); retry2 != retry {
		t.Fatalf("lockout extended: %v -> %v", retry, retry2)
	}

	// After the lockout expires the ip is free, and success-style reset
	// clears a partially filled window.
	now = now.Add(authLockout + time.Second)
	if _, locked := l.locked("1.2.3.4"); locked {
		t.Fatal("still locked after lockout expired")
	}
	for i := 0; i < authMaxFailures-1; i++ {
		l.recordFailure("1.2.3.4")
	}
	l.reset("1.2.3.4")
	for i := 0; i < authMaxFailures-1; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatal("lockout triggered after reset with too few failures")
		}
	}

	// Failures older than the window no longer count.
	now = now.Add(authFailWindow + time.Second)
	if l.recordFailure("1.2.3.4") {
		t.Fatal("stale-window failure triggered lockout")
	}
}

func TestAuthLimiterConcurrentFastPath(t *testing.T) {
	l := newAuthLimiter()
	l.reset("192.0.2.1")
	if _, locked := l.locked("192.0.2.1"); locked {
		t.Fatal("fresh ip locked")
	}

	const workers = 8
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			ip := fmt.Sprintf("198.51.100.%d", w)
			lockouts := 0
			for i := 0; i < authMaxFailures; i++ {
				_, _ = l.locked(ip)
				if l.recordFailure(ip) {
					lockouts++
				}
			}
			if lockouts != 1 {
				t.Errorf("%s lockouts = %d, want 1", ip, lockouts)
			}
			if _, locked := l.locked(ip); !locked {
				t.Errorf("%s not locked after threshold", ip)
			}
			l.reset(ip)
			if _, locked := l.locked(ip); locked {
				t.Errorf("%s still locked after reset", ip)
			}
		}(w)
	}
	wg.Wait()

	for i := 0; i < authMaxFailures-1; i++ {
		if l.recordFailure("203.0.113.9") {
			t.Fatalf("failure %d triggered lockout early", i+1)
		}
	}
	if !l.recordFailure("203.0.113.9") {
		t.Fatal("threshold failure did not trigger lockout")
	}
	if _, locked := l.locked("203.0.113.9"); !locked {
		t.Fatal("not locked after threshold")
	}
}

func TestPresentedAccessKey(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.test/bucket/key", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=nimbusabc123/20261210/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=00")
	if got := presentedAccessKey(req); got != "nimbusabc123" {
		t.Fatalf("header key = %q, want nimbusabc123", got)
	}

	req = httptest.NewRequest(http.MethodGet, "http://example.test/bucket/key?X-Amz-Credential=nimbusxyz/20261210/us-east-1/s3/aws4_request", nil)
	if got := presentedAccessKey(req); got != "nimbusxyz" {
		t.Fatalf("presigned key = %q, want nimbusxyz", got)
	}

	req = httptest.NewRequest(http.MethodGet, "http://example.test/bucket/key", nil)
	if got := presentedAccessKey(req); got != "" {
		t.Fatalf("no-auth key = %q, want empty", got)
	}
}

// rawFailedAuth issues one request with a fake access key (rejected with
// InvalidAccessKeyId) and returns the status code.
func rawFailedAuth(t *testing.T, baseURL string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/bucket/key", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=fake-access-key/20261210/us-east-1/s3/aws4_request, "+
		"SignedHeaders=host;x-amz-date, Signature="+strings.Repeat("0", 64))
	req.Header.Set("X-Amz-Date", "20261210T000000Z")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestS3AuthFailuresLockOutIPAndNotifyTelegram(t *testing.T) {
	svc, ts, _ := newTestServer(t)

	var mu sync.Mutex
	var alerts []string
	// Limiter must work (and alert) even with IP Guard mode off.
	svc.IPGuard = app.NewIPGuard(nil, app.IPGuardOff, nil, nil, func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		alerts = append(alerts, text)
		return nil
	}, "test", nil)

	// authMaxFailures-1 failures, then a successful auth resets the counter.
	for i := 0; i < authMaxFailures-1; i++ {
		if code := rawFailedAuth(t, ts.URL); code != http.StatusForbidden {
			t.Fatalf("failure %d: status = %d, want 403", i+1, code)
		}
	}
	if _, err := minioClient(t, ts).ListBuckets(context.Background()); err != nil {
		t.Fatalf("valid auth after failures: %v", err)
	}

	// Another authMaxFailures-1 failures must still be plain 403 (proving
	// the success reset the counter); the next one triggers the lockout.
	for i := 0; i < authMaxFailures; i++ {
		if code := rawFailedAuth(t, ts.URL); code != http.StatusForbidden {
			t.Fatalf("post-reset failure %d: status = %d, want 403", i+1, code)
		}
	}

	// Now locked out: even a request with valid credentials is rejected
	// with 429 before verification, and Retry-After is set.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/bucket/key", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=fake-access-key/20261210/us-east-1/s3/aws4_request, "+
		"SignedHeaders=host;x-amz-date, Signature="+strings.Repeat("0", 64))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("locked-out status = %d, want 429 (body %s)", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), codeSlowDown) {
		t.Fatalf("locked-out body = %s, want SlowDown code", body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("locked-out response missing Retry-After")
	}

	// The lockout alert (with the client IP) is sent to Telegram async.
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(alerts)
		var text string
		if n > 0 {
			text = alerts[0]
		}
		mu.Unlock()
		if n > 0 {
			for _, want := range []string{"127.0.0.1", "locked out", "InvalidAccessKeyId", "fake-access-key"} {
				if !strings.Contains(text, want) {
					t.Fatalf("telegram alert missing %q:\n%s", want, text)
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no telegram alert received for lockout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
