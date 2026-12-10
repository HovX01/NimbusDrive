package domain

import (
	"context"
	"time"
)

// PasskeyCredential is one registered WebAuthn credential bound to a Telegram
// account. PublicKey is the COSE-encoded public key and never leaves the server.
type PasskeyCredential struct {
	ID             string     `json:"id"`
	TelegramID     int64      `json:"telegram_id"`
	CredentialID   string     `json:"credential_id,omitempty"` // base64url (raw) credential id
	Name           string     `json:"name"`
	PublicKey      []byte     `json:"-"`
	SignCount      uint32     `json:"sign_count"`
	Transports     []string   `json:"transports,omitempty"`
	BackupEligible bool       `json:"backup_eligible"`
	BackupState    bool       `json:"backup_state"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
}

// TOTPConfig is the enrolled authenticator-app factor for an account. The
// secret is stored encrypted (see app.TOTP) — SecretEnc is never the plaintext.
type TOTPConfig struct {
	TelegramID int64
	SecretEnc  string
	CreatedAt  time.Time
	LastStep   int64
}

// PasskeyRepository persists WebAuthn credentials.
type PasskeyRepository interface {
	CreatePasskey(ctx context.Context, cred PasskeyCredential) error
	GetPasskey(ctx context.Context, credentialID string) (PasskeyCredential, error)
	ListPasskeys(ctx context.Context, telegramID int64) ([]PasskeyCredential, error)
	UpdatePasskeyAfterLogin(ctx context.Context, credentialID string, signCount uint32, backupState bool, at time.Time) error
	RenamePasskey(ctx context.Context, telegramID int64, id, name string) error
	DeletePasskey(ctx context.Context, telegramID int64, id string) error
	CountPasskeys(ctx context.Context) (int, error)
}

// TOTPRepository persists authenticator-app (TOTP) factors.
type TOTPRepository interface {
	GetTOTP(ctx context.Context, telegramID int64) (TOTPConfig, error)
	GetFirstTOTP(ctx context.Context) (TOTPConfig, error)
	UpsertTOTP(ctx context.Context, cfg TOTPConfig) error
	SetTOTPLastStep(ctx context.Context, telegramID int64, step int64) error
	DeleteTOTP(ctx context.Context, telegramID int64) error
	HasTOTP(ctx context.Context) (bool, error)
}
