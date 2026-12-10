package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

func TestPasskeyAndTOTPStore(t *testing.T) {
	dir := t.TempDir()
	st, err := Open("sqlite://" + filepath.Join(dir, "passkey.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	cred := domain.PasskeyCredential{
		ID:           "row-1",
		TelegramID:   42,
		CredentialID: "Y3JlZC0x",
		Name:         "Laptop",
		PublicKey:    []byte{1, 2, 3},
		SignCount:    3,
		Transports:   []string{"internal"},
		CreatedAt:    time.Now().UTC(),
	}
	if err := st.CreatePasskey(ctx, cred); err != nil {
		t.Fatal(err)
	}
	if err := st.CreatePasskey(ctx, cred); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate credential err = %v, want conflict", err)
	}
	got, err := st.GetPasskey(ctx, "Y3JlZC0x")
	if err != nil {
		t.Fatal(err)
	}
	if got.TelegramID != 42 || got.Name != "Laptop" || len(got.PublicKey) != 3 {
		t.Fatalf("unexpected passkey: %+v", got)
	}
	list, err := st.ListPasskeys(ctx, 42)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if list, _ := st.ListPasskeys(ctx, 99); len(list) != 0 {
		t.Fatal("passkeys leaked across users")
	}
	if n, _ := st.CountPasskeys(ctx); n != 1 {
		t.Fatalf("count = %d", n)
	}
	if err := st.UpdatePasskeyAfterLogin(ctx, "Y3JlZC0x", 9, true, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetPasskey(ctx, "Y3JlZC0x")
	if got.SignCount != 9 || !got.BackupState || got.LastUsedAt == nil {
		t.Fatalf("after login: %+v", got)
	}
	if err := st.RenamePasskey(ctx, 99, "row-1", "Hacked"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-user rename err = %v", err)
	}
	if err := st.RenamePasskey(ctx, 42, "row-1", "Phone"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePasskey(ctx, 42, "row-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPasskey(ctx, "Y3JlZC0x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted passkey err = %v", err)
	}

	// TOTP factor lifecycle.
	if ok, _ := st.HasTOTP(ctx); ok {
		t.Fatal("totp present before enroll")
	}
	cfg := domain.TOTPConfig{TelegramID: 42, SecretEnc: "enc", CreatedAt: time.Now().UTC(), LastStep: 5}
	if err := st.UpsertTOTP(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	gotCfg, err := st.GetFirstTOTP(ctx)
	if err != nil || gotCfg.TelegramID != 42 || gotCfg.LastStep != 5 {
		t.Fatalf("totp = %+v, %v", gotCfg, err)
	}
	if err := st.SetTOTPLastStep(ctx, 42, 6); err != nil {
		t.Fatal(err)
	}
	if gotCfg, _ = st.GetTOTP(ctx, 42); gotCfg.LastStep != 6 {
		t.Fatalf("last step = %d", gotCfg.LastStep)
	}
	if err := st.DeleteTOTP(ctx, 42); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.HasTOTP(ctx); ok {
		t.Fatal("totp present after delete")
	}
}
