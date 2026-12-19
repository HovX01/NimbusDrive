package s3gw

import (
	"sync"
	"testing"
)

func TestCredentialLoaderDetectsRotationAndReadOnlyChange(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Enabled:   true,
		AccessKey: "old-access",
		SecretKey: "old-secret",
		Region:    "us-east-1",
		Credentials: []Credential{{
			ID: PrimaryCredentialID, Label: "Primary",
			AccessKey: "old-access", SecretKey: "old-secret", Primary: true,
		}},
	}
	if err := persist(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loader := NewCredentialLoader(dir, false, "us-east-1")

	cred, ok, err := loader.Authenticate("old-access", "old-secret")
	if err != nil || !ok || cred.AccessKey != "old-access" {
		t.Fatalf("initial authenticate = %+v ok=%v err=%v", cred, ok, err)
	}
	if cred, ok, err := loader.Authenticate("old-access", "wrong"); err != nil || ok {
		t.Fatalf("wrong secret authenticate = %+v ok=%v err=%v", cred, ok, err)
	}

	// Atomically persist a rotated keypair and a read-only flag; the loader
	// must invalidate its in-memory snapshot by file identity.
	cfg.AccessKey, cfg.SecretKey = "new-access", "new-secret"
	cfg.Credentials[0].AccessKey, cfg.Credentials[0].SecretKey = "new-access", "new-secret"
	cfg.Credentials[0].ReadOnly = true
	if err := persist(dir, cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := loader.Authenticate("old-access", "old-secret"); err != nil || ok {
		t.Fatalf("old credentials still accepted: ok=%v err=%v", ok, err)
	}
	cred, ok, err = loader.Authenticate("new-access", "new-secret")
	if err != nil || !ok || !cred.ReadOnly {
		t.Fatalf("rotated authenticate = %+v ok=%v err=%v", cred, ok, err)
	}
	loaded, err := loader.Load()
	if err != nil || loaded.AccessKey != "new-access" || loaded.Credentials[0].SecretKey != "new-secret" {
		t.Fatalf("Load after rotation = %+v err=%v", loaded, err)
	}
}

func TestCredentialLoaderConcurrentAuthenticate(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		Enabled:   true,
		AccessKey: "access",
		SecretKey: "secret",
		Region:    "us-east-1",
		Credentials: []Credential{{
			ID: PrimaryCredentialID, Label: "Primary",
			AccessKey: "access", SecretKey: "secret", Primary: true,
		}},
	}
	if err := persist(dir, cfg); err != nil {
		t.Fatal(err)
	}
	loader := NewCredentialLoader(dir, false, "us-east-1")

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, ok, err := loader.Authenticate("access", "secret"); err != nil || !ok {
					t.Errorf("authenticate ok=%v err=%v", ok, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
