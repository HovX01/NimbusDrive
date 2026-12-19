package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

const (
	totpPeriod     = 30 * time.Second
	totpDigits     = 6
	totpWindow     = 1 // accept previous/next step for clock skew
	totpSecretSize = 20
)

type pendingTOTPEnroll struct {
	telegramID int64
	secret     []byte
	expires    time.Time
}

type totpAttemptState struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
}

const (
	totpMaxFailures = 5
	totpLockout     = 10 * time.Minute
	totpAttemptWin  = 10 * time.Minute
	totpAttemptCap  = 10000
)

// hotpCode computes an RFC 4226 HOTP value.
func hotpCode(secret []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset])&0x7f)<<24 |
		(uint32(sum[offset+1])&0xff)<<16 |
		(uint32(sum[offset+2])&0xff)<<8 |
		(uint32(sum[offset+3]) & 0xff)
	return fmt.Sprintf("%06d", value%1000000)
}

// totpStepFor returns the matching step (current ± window) for a code, or -1.
func totpStepFor(secret []byte, code string, at time.Time) int64 {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits {
		return -1
	}
	for i := range code {
		if code[i] < '0' || code[i] > '9' {
			return -1
		}
	}
	step := at.Unix() / int64(totpPeriod/time.Second)
	for d := int64(-totpWindow); d <= totpWindow; d++ {
		candidate := step + d
		if candidate < 0 {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(hotpCode(secret, uint64(candidate))), []byte(code)) == 1 {
			return candidate
		}
	}
	return -1
}

// TOTP secrets are AES-GCM encrypted with a key derived from the JWT secret,
// so the DB alone does not reveal the factor. Rotating JWT_SECRET invalidates
// enrolled factors (re-enroll after rotation).
func (s *Services) totpCipher() (cipher.AEAD, error) {
	if len(s.JWTSecret) == 0 {
		return nil, domain.ErrNotConfigured
	}
	key := sha256.Sum256(append(append([]byte{}, s.JWTSecret...), []byte("nimbus-totp-v1")...))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *Services) encryptTOTPSecret(secret []byte) (string, error) {
	gcm, err := s.totpCipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, secret, nil)
	return base64.StdEncoding.EncodeToString(append(nonce, ct...)), nil
}

func (s *Services) decryptTOTPSecret(enc string) ([]byte, error) {
	gcm, err := s.totpCipher()
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(raw) < gcm.NonceSize() {
		return nil, fmt.Errorf("%w: corrupt totp secret", domain.ErrValidation)
	}
	return gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
}

// BeginTOTPEnrollment generates a pending secret and returns it (base32) plus
// the otpauth:// URI for authenticator apps. Nothing is persisted until the
// user confirms with a valid code.
func (s *Services) BeginTOTPEnrollment(ctx context.Context, profile domain.UserProfile) (challengeID, secretB32, otpauthURI string, err error) {
	if s.TOTP == nil {
		return "", "", "", domain.ErrNotConfigured
	}
	if s.TOTPEnabledFor(ctx, profile.TelegramID) {
		return "", "", "", fmt.Errorf("%w: authenticator already enabled — disable it first", domain.ErrConflict)
	}
	secret := make([]byte, totpSecretSize)
	if _, err := rand.Read(secret); err != nil {
		return "", "", "", err
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", "", err
	}
	challengeID = hex.EncodeToString(raw[:])
	s.passkeyMu.Lock()
	if s.totpPending == nil {
		s.totpPending = make(map[string]pendingTOTPEnroll)
	}
	now := time.Now()
	for k, p := range s.totpPending {
		if now.After(p.expires) {
			delete(s.totpPending, k)
		}
	}
	if len(s.totpPending) >= maxPendingChallenges {
		s.passkeyMu.Unlock()
		return "", "", "", fmt.Errorf("%w: too many pending enrollments — try again shortly", domain.ErrValidation)
	}
	s.totpPending[challengeID] = pendingTOTPEnroll{telegramID: profile.TelegramID, secret: secret, expires: now.Add(10 * time.Minute)}
	s.passkeyMu.Unlock()

	secretB32 = base32.StdEncoding.EncodeToString(secret)
	label := passkeyUserFromProfile(profile)
	otpauthURI = "otpauth://totp/" + url.PathEscape("Nimbus:"+label) +
		"?secret=" + secretB32 + "&issuer=Nimbus&digits=6&period=30"
	return challengeID, secretB32, otpauthURI, nil
}

// ConfirmTOTPEnrollment verifies a first code and persists the factor.
func (s *Services) ConfirmTOTPEnrollment(ctx context.Context, profile domain.UserProfile, challengeID, code string) error {
	if s.TOTP == nil {
		return domain.ErrNotConfigured
	}
	if s.TOTPEnabledFor(ctx, profile.TelegramID) {
		return fmt.Errorf("%w: authenticator already enabled — disable it first", domain.ErrConflict)
	}
	s.passkeyMu.Lock()
	pending, ok := s.totpPending[challengeID]
	if ok {
		delete(s.totpPending, challengeID)
	}
	s.passkeyMu.Unlock()
	if !ok || pending.telegramID != profile.TelegramID || time.Now().After(pending.expires) {
		return fmt.Errorf("%w: enrollment expired — start again", domain.ErrValidation)
	}
	step := totpStepFor(pending.secret, code, time.Now())
	if step < 0 {
		return fmt.Errorf("%w: invalid authenticator code", domain.ErrValidation)
	}
	enc, err := s.encryptTOTPSecret(pending.secret)
	if err != nil {
		return err
	}
	return s.TOTP.UpsertTOTP(ctx, domain.TOTPConfig{
		TelegramID: profile.TelegramID,
		SecretEnc:  enc,
		CreatedAt:  time.Now().UTC(),
		LastStep:   step,
	})
}

// DisableTOTP removes the factor after verifying a current code.
func (s *Services) DisableTOTP(ctx context.Context, profile domain.UserProfile, code string) error {
	if s.TOTP == nil {
		return domain.ErrNotConfigured
	}
	cfg, err := s.TOTP.GetTOTP(ctx, profile.TelegramID)
	if err != nil {
		return err
	}
	secret, err := s.decryptTOTPSecret(cfg.SecretEnc)
	if err != nil {
		return err
	}
	if totpStepFor(secret, code, time.Now()) < 0 {
		return fmt.Errorf("%w: invalid authenticator code", domain.ErrValidation)
	}
	return s.TOTP.DeleteTOTP(ctx, profile.TelegramID)
}

// TOTPEnabledFor reports whether the account has a TOTP factor.
func (s *Services) TOTPEnabledFor(ctx context.Context, telegramID int64) bool {
	if s.TOTP == nil {
		return false
	}
	_, err := s.TOTP.GetTOTP(ctx, telegramID)
	return err == nil
}

// HasTOTP reports whether any TOTP factor exists (for the login screen).
func (s *Services) HasTOTP(ctx context.Context) bool {
	if s.TOTP == nil {
		return false
	}
	ok, err := s.TOTP.HasTOTP(ctx)
	return err == nil && ok
}

func (s *Services) totpLocked(ip string) bool {
	s.passkeyMu.Lock()
	defer s.passkeyMu.Unlock()
	st := s.totpAttempts[ip]
	if st == nil {
		return false
	}
	now := time.Now()
	if !now.Before(st.lockedUntil) && now.Sub(st.windowStart) > totpAttemptWin {
		delete(s.totpAttempts, ip)
		return false
	}
	return now.Before(st.lockedUntil)
}

// totpPruneLocked drops expired attempt entries so an attacker rotating
// source IPs cannot grow the map without bound.
func (s *Services) totpPruneLocked(now time.Time) {
	for ip, st := range s.totpAttempts {
		if st == nil || (now.Sub(st.windowStart) > totpAttemptWin && !now.Before(st.lockedUntil)) {
			delete(s.totpAttempts, ip)
		}
	}
}

func (s *Services) totpRecordFailure(ip string) {
	s.passkeyMu.Lock()
	defer s.passkeyMu.Unlock()
	if s.totpAttempts == nil {
		s.totpAttempts = make(map[string]*totpAttemptState)
	}
	now := time.Now()
	st := s.totpAttempts[ip]
	if st == nil && len(s.totpAttempts) >= totpAttemptCap {
		s.totpPruneLocked(now)
		if len(s.totpAttempts) >= totpAttemptCap {
			return
		}
	}
	if st == nil || now.Sub(st.windowStart) > totpAttemptWin {
		st = &totpAttemptState{windowStart: now}
		s.totpAttempts[ip] = st
	}
	st.failures++
	if st.failures >= totpMaxFailures {
		st.lockedUntil = now.Add(totpLockout)
		st.failures = 0
		st.windowStart = now
	}
}

func (s *Services) totpResetAttempts(ip string) {
	s.passkeyMu.Lock()
	defer s.passkeyMu.Unlock()
	delete(s.totpAttempts, ip)
}

// VerifyTOTPUnlock validates a gate code and returns an unlock token.
// Codes are single-use (step must exceed the last consumed step) and
// failures are rate-limited per client IP (5 per 10 minutes → 10 min lock).
func (s *Services) VerifyTOTPUnlock(ctx context.Context, code, clientIP string) (string, error) {
	if s.TOTP == nil {
		return "", domain.ErrNotConfigured
	}
	if clientIP != "" && s.totpLocked(clientIP) {
		return "", fmt.Errorf("%w: too many attempts — try again later", domain.ErrUnauthorized)
	}
	cfg, err := s.TOTP.GetFirstTOTP(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", fmt.Errorf("%w: authenticator not enabled", domain.ErrValidation)
		}
		return "", err
	}
	fail := func(err error) (string, error) {
		if clientIP != "" {
			s.totpRecordFailure(clientIP)
		}
		return "", err
	}
	secret, err := s.decryptTOTPSecret(cfg.SecretEnc)
	if err != nil {
		return "", err
	}
	step := totpStepFor(secret, code, time.Now())
	if step < 0 || step <= cfg.LastStep {
		return fail(fmt.Errorf("%w: invalid authenticator code", domain.ErrUnauthorized))
	}
	if err := s.TOTP.SetTOTPLastStep(ctx, cfg.TelegramID, step); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return fail(fmt.Errorf("%w: invalid authenticator code", domain.ErrUnauthorized))
		}
		return "", err
	}
	if clientIP != "" {
		s.totpResetAttempts(clientIP)
	}
	return s.MintUnlockToken(cfg.TelegramID, "totp:"+cfg.CreatedAt.UTC().Format(time.RFC3339Nano))
}
