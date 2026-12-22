package app

import (
	"context"
	"encoding/base32"
	"fmt"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/vrc/nimbus/internal/domain"
)

func TestHOTPCodeRFC4226(t *testing.T) {
	secret := []byte("12345678901234567890")
	want := []string{"755224", "287082", "359152", "969429", "338314"}
	for counter, w := range want {
		if got := hotpCode(secret, uint64(counter)); got != w {
			t.Fatalf("counter %d: got %s want %s", counter, got, w)
		}
	}
	// RFC 6238: at T=59s (step 1) the 8-digit value is 94287082 -> 6-digit 287082.
	at := time.Unix(59, 0)
	if step := totpStepFor(secret, "287082", at); step != 1 {
		t.Fatalf("step = %d, want 1", step)
	}
	if step := totpStepFor(secret, "000000", at); step != -1 {
		t.Fatalf("bad code step = %d, want -1", step)
	}
}

type fakeTOTPRepo struct{ cfg domain.TOTPConfig }

func (f *fakeTOTPRepo) GetTOTP(_ context.Context, id int64) (domain.TOTPConfig, error) {
	if f.cfg.TelegramID != id || f.cfg.SecretEnc == "" {
		return domain.TOTPConfig{}, domain.ErrNotFound
	}
	return f.cfg, nil
}
func (f *fakeTOTPRepo) GetFirstTOTP(_ context.Context) (domain.TOTPConfig, error) {
	if f.cfg.SecretEnc == "" {
		return domain.TOTPConfig{}, domain.ErrNotFound
	}
	return f.cfg, nil
}
func (f *fakeTOTPRepo) UpsertTOTP(_ context.Context, cfg domain.TOTPConfig) error {
	f.cfg = cfg
	return nil
}
func (f *fakeTOTPRepo) SetTOTPLastStep(_ context.Context, _ int64, step int64) error {
	f.cfg.LastStep = step
	return nil
}
func (f *fakeTOTPRepo) DeleteTOTP(_ context.Context, _ int64) error {
	f.cfg = domain.TOTPConfig{}
	return nil
}
func (f *fakeTOTPRepo) HasTOTP(_ context.Context) (bool, error) {
	return f.cfg.SecretEnc != "", nil
}

func TestTOTPEnrollUnlockReplayAndLockout(t *testing.T) {
	repo := &fakeTOTPRepo{}
	svc := &Services{JWTSecret: []byte("test-jwt-secret-for-totp"), JWTTTL: time.Hour, TOTP: repo}
	ctx := context.Background()
	profile := domain.UserProfile{TelegramID: 42, Username: "vault"}

	challengeID, secretB32, uri, err := svc.BeginTOTPEnrollment(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	if uri == "" || secretB32 == "" {
		t.Fatalf("enrollment uri/secret empty: %q %q", uri, secretB32)
	}
	secret, err := base32.StdEncoding.DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	nowStep := uint64(time.Now().Unix() / 30)
	codeNow := hotpCode(secret, nowStep)
	if err := svc.ConfirmTOTPEnrollment(ctx, profile, challengeID, codeNow); err != nil {
		t.Fatal(err)
	}
	if repo.cfg.SecretEnc == "" || repo.cfg.SecretEnc == secretB32 {
		t.Fatal("secret must be stored encrypted, not plaintext")
	}

	// Fresh code at the next step unlocks and yields a gate-only token.
	nextCode := hotpCode(secret, nowStep+1)
	token, err := svc.VerifyTOTPUnlock(ctx, nextCode, "203.0.113.1")
	if err != nil {
		t.Fatal(err)
	}
	if !svc.IsUnlockToken(token) {
		t.Fatal("expected valid unlock token")
	}
	if _, err := svc.ParseToken(token); err == nil {
		t.Fatal("unlock token must not parse as a session token")
	}
	// Replay of the consumed step is rejected.
	if _, err := svc.VerifyTOTPUnlock(ctx, nextCode, "203.0.113.1"); err == nil {
		t.Fatal("replayed code accepted")
	}

	// Five failures lock the IP out.
	for i := 0; i < 5; i++ {
		_, _ = svc.VerifyTOTPUnlock(ctx, "000000", "198.51.100.9")
	}
	freshCode := hotpCode(secret, uint64(time.Now().Unix()/30)+1)
	if _, err := svc.VerifyTOTPUnlock(ctx, freshCode, "198.51.100.9"); err == nil {
		t.Fatal("locked-out IP accepted")
	}

	// Disable with a current code.
	if err := svc.DisableTOTP(ctx, profile, hotpCode(secret, uint64(time.Now().Unix()/30))); err != nil {
		t.Fatal(err)
	}
	if svc.TOTPEnabledFor(ctx, 42) {
		t.Fatal("totp still enabled after disable")
	}
}

func TestTOTPGlobalFailureCapAcrossIPs(t *testing.T) {
	repo := &fakeTOTPRepo{}
	svc := &Services{JWTSecret: []byte("test-jwt-secret-for-totp"), JWTTTL: time.Hour, TOTP: repo}
	ctx := context.Background()
	profile := domain.UserProfile{TelegramID: 42, Username: "vault"}

	challengeID, secretB32, _, err := svc.BeginTOTPEnrollment(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := base32.StdEncoding.DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	nowStep := uint64(time.Now().Unix() / 30)
	if err := svc.ConfirmTOTPEnrollment(ctx, profile, challengeID, hotpCode(secret, nowStep)); err != nil {
		t.Fatal(err)
	}

	// Failures spread over distinct source IPs (under the per-IP threshold)
	// still trip the global cap and block a fresh IP from trying a valid code.
	for i := 0; i < totpGlobalMaxFailures; i++ {
		ip := fmt.Sprintf("198.51.100.%d", i+1)
		if _, err := svc.VerifyTOTPUnlock(ctx, "bad", ip); err == nil {
			t.Fatalf("failure %d unexpectedly accepted", i+1)
		}
	}
	freshCode := hotpCode(secret, nowStep+1)
	if _, err := svc.VerifyTOTPUnlock(ctx, freshCode, "203.0.113.50"); err == nil {
		t.Fatal("fresh IP accepted while global TOTP lockout active")
	}
}

func TestAccessUnlockTokenBoundToSecret(t *testing.T) {
	svc := &Services{JWTSecret: []byte("test-jwt-secret-for-access"), JWTTTL: time.Hour}
	token, err := svc.MintAccessUnlockToken("access-secret-1")
	if err != nil {
		t.Fatal(err)
	}
	if !svc.IsAccessUnlockToken(token, "access-secret-1") {
		t.Fatal("valid access unlock token rejected")
	}
	if svc.IsAccessUnlockToken(token, "access-secret-2") {
		t.Fatal("token accepted for a different access secret")
	}
	if svc.IsUnlockToken(token) {
		t.Fatal("access unlock token accepted as a passkey/TOTP unlock token")
	}
	if _, err := svc.ParseToken(token); err == nil {
		t.Fatal("access unlock token accepted as a session token")
	}
	svc.RevokeGateToken(token)
	if svc.IsAccessUnlockToken(token, "access-secret-1") {
		t.Fatal("revoked access unlock token still accepted")
	}
}

func TestUnlockTokenRoundTrip(t *testing.T) {
	svc := &Services{JWTSecret: []byte("another-secret"), JWTTTL: time.Hour}
	token, err := svc.MintUnlockToken(7)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.IsUnlockToken(token) {
		t.Fatal("minted unlock token rejected")
	}
	other := &Services{JWTSecret: []byte("wrong-secret"), JWTTTL: time.Hour}
	if other.IsUnlockToken(token) {
		t.Fatal("token accepted under wrong secret")
	}
	session, err := svc.issueToken(domain.UserProfile{TelegramID: 7})
	if err != nil {
		t.Fatal(err)
	}
	if svc.IsUnlockToken(session) {
		t.Fatal("session token accepted as unlock token")
	}
	if _, err := svc.ParseToken(session); err != nil {
		t.Fatalf("session token rejected: %v", err)
	}
}

func TestUnlockTokenCappedAt24Hours(t *testing.T) {
	// Even with a 1-week session TTL, the JS-readable gate-unlock token
	// must stay short-lived.
	svc := &Services{JWTSecret: []byte("another-secret"), JWTTTL: 7 * 24 * time.Hour}
	token, err := svc.MintUnlockToken(7)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jwt.ParseWithClaims(token, &tokenClaims{}, func(tok *jwt.Token) (any, error) {
		return svc.JWTSecret, nil
	})
	if err != nil || !parsed.Valid {
		t.Fatalf("parse minted unlock token: %v", err)
	}
	claims := parsed.Claims.(*tokenClaims)
	if got := claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time); got != 24*time.Hour {
		t.Fatalf("unlock token lifetime = %v, want 24h cap", got)
	}
	// The session token keeps the full configured lifetime.
	raw, err := svc.issueToken(domain.UserProfile{TelegramID: 7})
	if err != nil {
		t.Fatal(err)
	}
	sessionClaims, err := svc.ParseToken(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := sessionClaims.ExpiresAt.Time.Sub(sessionClaims.IssuedAt.Time); got != 7*24*time.Hour {
		t.Fatalf("session token lifetime = %v, want 168h", got)
	}
}

func TestRevokeTokenInvalidatesSessionOnly(t *testing.T) {
	svc := &Services{JWTSecret: []byte("another-secret"), JWTTTL: time.Hour}
	token, err := svc.issueToken(domain.UserProfile{TelegramID: 7})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.issueToken(domain.UserProfile{TelegramID: 7})
	if err != nil {
		t.Fatal(err)
	}
	svc.RevokeToken(token)
	if _, err := svc.ParseToken(token); err == nil {
		t.Fatal("revoked session token still parses")
	}
	if _, err := svc.ParseToken(other); err != nil {
		t.Fatalf("unrevoked session token rejected: %v", err)
	}
	// Revoking garbage / unlock tokens is a no-op, not a panic, and unlock
	// tokens are never consumed by the session revocation path.
	svc.RevokeToken("not-a-jwt")
	unlock, err := svc.MintUnlockToken(7)
	if err != nil {
		t.Fatal(err)
	}
	svc.RevokeToken(unlock)
	if !svc.IsUnlockToken(unlock) {
		t.Fatal("unlock token consumed by session revocation")
	}
}
