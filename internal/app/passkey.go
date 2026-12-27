package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/domain"
)

// WebAuthnRP identifies the relying party + allowed origins for one ceremony,
// derived by the HTTP layer from the request Host/Origin.
type WebAuthnRP struct {
	ID      string
	Origins []string
}

type pendingWebAuthn struct {
	session    *webauthn.SessionData
	telegramID int64
	label      string
	purpose    string // "register" | "login"
	expires    time.Time
}

const (
	passkeyPurposeRegister = "register"
	passkeyPurposeLogin    = "login"
	passkeyChallengeTTL    = 5 * time.Minute
	// maxPendingChallenges bounds the in-memory pending-ceremony maps
	// (passkey/TOTP enrollment, social OAuth state) so unauthenticated
	// ceremony-start spam cannot grow them without limit within a TTL.
	maxPendingChallenges = 4096
)

// passkeyUser adapts a Telegram account to webauthn.User. The handle is the
// 8-byte big-endian Telegram ID — stable across registrations for the account.
type passkeyUser struct {
	telegramID int64
	name       string
	creds      []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(u.telegramID))
	return b[:]
}

func (u *passkeyUser) WebAuthnName() string        { return u.name }
func (u *passkeyUser) WebAuthnDisplayName() string { return u.name }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	return u.creds
}

func passkeyUserFromProfile(p domain.UserProfile) string {
	if p.Username != "" {
		return p.Username
	}
	if p.FirstName != "" {
		return p.FirstName
	}
	return fmt.Sprintf("nimbus-%d", p.TelegramID)
}

func (s *Services) newWebAuthn(rp WebAuthnRP) (*webauthn.WebAuthn, error) {
	if strings.TrimSpace(rp.ID) == "" {
		return nil, fmt.Errorf("%w: missing relying party id", domain.ErrValidation)
	}
	return webauthn.New(&webauthn.Config{
		RPDisplayName: "Nimbus",
		RPID:          rp.ID,
		RPOrigins:     rp.Origins,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		},
	})
}

func credentialToWebAuthn(rec domain.PasskeyCredential) webauthn.Credential {
	rawID, _ := base64.RawURLEncoding.DecodeString(rec.CredentialID)
	var transports []protocol.AuthenticatorTransport
	for _, t := range rec.Transports {
		transports = append(transports, protocol.AuthenticatorTransport(t))
	}
	return webauthn.Credential{
		ID:        rawID,
		PublicKey: rec.PublicKey,
		Transport: transports,
		Flags: webauthn.CredentialFlags{
			BackupEligible: rec.BackupEligible,
			BackupState:    rec.BackupState,
		},
		Authenticator: webauthn.Authenticator{SignCount: rec.SignCount},
	}
}

func (s *Services) loadPasskeyUser(ctx context.Context, telegramID int64, name string) (*passkeyUser, error) {
	u := &passkeyUser{telegramID: telegramID, name: name}
	if s.Passkeys == nil {
		return u, nil
	}
	recs, err := s.Passkeys.ListPasskeys(ctx, telegramID)
	if err != nil {
		return nil, err
	}
	for _, rec := range recs {
		u.creds = append(u.creds, credentialToWebAuthn(rec))
	}
	return u, nil
}

func (s *Services) storePasskeyChallenge(purpose string, telegramID int64, label string, session *webauthn.SessionData) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw[:])
	s.passkeyMu.Lock()
	defer s.passkeyMu.Unlock()
	if s.passkeyPending == nil {
		s.passkeyPending = make(map[string]pendingWebAuthn)
	}
	now := time.Now()
	for k, p := range s.passkeyPending {
		if now.After(p.expires) {
			delete(s.passkeyPending, k)
		}
	}
	if len(s.passkeyPending) >= maxPendingChallenges {
		return "", fmt.Errorf("%w: too many pending sign-ins — try again shortly", domain.ErrValidation)
	}
	s.passkeyPending[id] = pendingWebAuthn{
		session:    session,
		telegramID: telegramID,
		label:      label,
		purpose:    purpose,
		expires:    now.Add(passkeyChallengeTTL),
	}
	return id, nil
}

func (s *Services) popPasskeyChallenge(id, purpose string) (pendingWebAuthn, error) {
	s.passkeyMu.Lock()
	defer s.passkeyMu.Unlock()
	p, ok := s.passkeyPending[id]
	if !ok || p.purpose != purpose || time.Now().After(p.expires) {
		return pendingWebAuthn{}, fmt.Errorf("%w: passkey challenge expired — try again", domain.ErrValidation)
	}
	delete(s.passkeyPending, id)
	return p, nil
}

// BeginPasskeyRegistration starts a registration ceremony for the signed-in
// Telegram account and returns the creation options JSON for the browser.
func (s *Services) BeginPasskeyRegistration(ctx context.Context, profile domain.UserProfile, rp WebAuthnRP, label string) (json.RawMessage, string, error) {
	if s.Passkeys == nil {
		return nil, "", domain.ErrNotConfigured
	}
	wa, err := s.newWebAuthn(rp)
	if err != nil {
		return nil, "", err
	}
	user, err := s.loadPasskeyUser(ctx, profile.TelegramID, passkeyUserFromProfile(profile))
	if err != nil {
		return nil, "", err
	}
	creation, session, err := wa.BeginRegistration(user,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationRequired,
		}),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
	)
	if err != nil {
		return nil, "", err
	}
	challengeID, err := s.storePasskeyChallenge(passkeyPurposeRegister, profile.TelegramID, strings.TrimSpace(label), session)
	if err != nil {
		return nil, "", err
	}
	options, err := json.Marshal(creation)
	if err != nil {
		return nil, "", err
	}
	return options, challengeID, nil
}

// FinishPasskeyRegistration validates the attestation and stores the credential.
func (s *Services) FinishPasskeyRegistration(ctx context.Context, profile domain.UserProfile, rp WebAuthnRP, challengeID string, credentialJSON []byte) (domain.PasskeyCredential, error) {
	if s.Passkeys == nil {
		return domain.PasskeyCredential{}, domain.ErrNotConfigured
	}
	pending, err := s.popPasskeyChallenge(challengeID, passkeyPurposeRegister)
	if err != nil {
		return domain.PasskeyCredential{}, err
	}
	if pending.telegramID != profile.TelegramID {
		return domain.PasskeyCredential{}, domain.ErrUnauthorized
	}
	wa, err := s.newWebAuthn(rp)
	if err != nil {
		return domain.PasskeyCredential{}, err
	}
	user, err := s.loadPasskeyUser(ctx, profile.TelegramID, passkeyUserFromProfile(profile))
	if err != nil {
		return domain.PasskeyCredential{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credentialJSON)
	if err != nil {
		return domain.PasskeyCredential{}, fmt.Errorf("%w: invalid passkey response", domain.ErrValidation)
	}
	cred, err := wa.CreateCredential(user, *pending.session, parsed)
	if err != nil {
		return domain.PasskeyCredential{}, fmt.Errorf("%w: passkey registration failed", domain.ErrValidation)
	}
	label := pending.label
	if label == "" {
		label = "Passkey"
	}
	var transports []string
	for _, t := range cred.Transport {
		transports = append(transports, string(t))
	}
	rec := domain.PasskeyCredential{
		ID:             uuid.NewString(),
		TelegramID:     profile.TelegramID,
		CredentialID:   base64.RawURLEncoding.EncodeToString(cred.ID),
		Name:           label,
		PublicKey:      cred.PublicKey,
		SignCount:      cred.Authenticator.SignCount,
		Transports:     transports,
		BackupEligible: cred.Flags.BackupEligible,
		BackupState:    cred.Flags.BackupState,
		CreatedAt:      time.Now().UTC(),
	}
	if err := s.Passkeys.CreatePasskey(ctx, rec); err != nil {
		return domain.PasskeyCredential{}, err
	}
	return rec, nil
}

func (s *Services) ListPasskeys(ctx context.Context, telegramID int64) ([]domain.PasskeyCredential, error) {
	if s.Passkeys == nil {
		return nil, domain.ErrNotConfigured
	}
	return s.Passkeys.ListPasskeys(ctx, telegramID)
}

func (s *Services) RenamePasskey(ctx context.Context, telegramID int64, id, name string) error {
	if s.Passkeys == nil {
		return domain.ErrNotConfigured
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return fmt.Errorf("%w: passkey name must be 1-80 characters", domain.ErrValidation)
	}
	return s.Passkeys.RenamePasskey(ctx, telegramID, id, name)
}

func (s *Services) DeletePasskey(ctx context.Context, telegramID int64, id string) error {
	if s.Passkeys == nil {
		return domain.ErrNotConfigured
	}
	return s.Passkeys.DeletePasskey(ctx, telegramID, id)
}

// HasPasskeys reports whether any passkey is registered (for the login screen).
func (s *Services) HasPasskeys(ctx context.Context) bool {
	if s.Passkeys == nil {
		return false
	}
	n, err := s.Passkeys.CountPasskeys(ctx)
	return err == nil && n > 0
}

// BeginPasskeyLogin starts a discoverable (usernameless) login ceremony. The
// authenticator reveals which credential/account is being used.
func (s *Services) BeginPasskeyLogin(rp WebAuthnRP) (json.RawMessage, string, error) {
	if s.Passkeys == nil || !s.HasPasskeys(context.Background()) {
		return nil, "", fmt.Errorf("%w: no passkeys registered", domain.ErrNotFound)
	}
	wa, err := s.newWebAuthn(rp)
	if err != nil {
		return nil, "", err
	}
	assertion, session, err := wa.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationRequired),
	)
	if err != nil {
		return nil, "", err
	}
	challengeID, err := s.storePasskeyChallenge(passkeyPurposeLogin, 0, "", session)
	if err != nil {
		return nil, "", err
	}
	options, err := json.Marshal(assertion)
	if err != nil {
		return nil, "", err
	}
	return options, challengeID, nil
}

// FinishPasskeyLogin validates the assertion and, when the passkey belongs to
// the server's currently authorized Telegram account, returns a full session
// (profile + session JWT) — passwordless sign-in with no access key or TOTP.
func (s *Services) FinishPasskeyLogin(ctx context.Context, rp WebAuthnRP, challengeID string, credentialJSON []byte) (domain.UserProfile, string, error) {
	if s.Passkeys == nil || s.TG == nil {
		return domain.UserProfile{}, "", domain.ErrNotConfigured
	}
	pending, err := s.popPasskeyChallenge(challengeID, passkeyPurposeLogin)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	wa, err := s.newWebAuthn(rp)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credentialJSON)
	if err != nil {
		return domain.UserProfile{}, "", fmt.Errorf("%w: invalid passkey response", domain.ErrValidation)
	}
	var matched *passkeyUser
	var matchedRec domain.PasskeyCredential
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		credID := base64.RawURLEncoding.EncodeToString(rawID)
		rec, err := s.Passkeys.GetPasskey(ctx, credID)
		if err != nil {
			return nil, err
		}
		if len(userHandle) == 8 {
			if got := int64(binary.BigEndian.Uint64(userHandle)); got != rec.TelegramID {
				return nil, fmt.Errorf("%w: credential user mismatch", domain.ErrUnauthorized)
			}
		}
		matchedRec = rec
		matched = &passkeyUser{
			telegramID: rec.TelegramID,
			name:       fmt.Sprintf("nimbus-%d", rec.TelegramID),
			creds:      []webauthn.Credential{credentialToWebAuthn(rec)},
		}
		return matched, nil
	}
	cred, err := wa.ValidateDiscoverableLogin(handler, *pending.session, parsed)
	if err != nil || matched == nil {
		return domain.UserProfile{}, "", fmt.Errorf("%w: passkey sign-in failed", domain.ErrUnauthorized)
	}
	ok, err := s.TG.IsAuthorized(ctx)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if !ok {
		return domain.UserProfile{}, "", fmt.Errorf("%w: telegram session is not authorized on server", domain.ErrNotAuthenticated)
	}
	profile, err := s.TG.CurrentUser(ctx)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if profile.TelegramID != matchedRec.TelegramID {
		return domain.UserProfile{}, "", fmt.Errorf("%w: passkey belongs to a different Telegram account", domain.ErrUnauthorized)
	}
	_ = s.Passkeys.UpdatePasskeyAfterLogin(ctx, matchedRec.CredentialID, cred.Authenticator.SignCount, cred.Flags.BackupState, time.Now().UTC())
	token, err := s.issueToken(profile)
	if err != nil {
		return domain.UserProfile{}, "", err
	}
	if s.Nodes != nil {
		if _, err := s.Nodes.EnsureRoot(ctx); err != nil {
			return domain.UserProfile{}, "", err
		}
	}
	return profile, token, nil
}
