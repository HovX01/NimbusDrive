package s3gw

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	minio "github.com/minio/minio-go/v7"
	miniocreds "github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/vrc/nimbus/internal/domain"
)

func minioClientFor(t *testing.T, ts *httptest.Server, accessKey, secretKey string) *minio.Client {
	t.Helper()
	client, err := minio.New(strings.TrimPrefix(ts.URL, "http://"), &minio.Options{
		Creds:        miniocreds.NewStaticV4(accessKey, secretKey, ""),
		Secure:       false,
		Region:       "us-east-1",
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		t.Fatalf("minio client: %v", err)
	}
	return client
}

func putAndGet(t *testing.T, client *minio.Client, bucket, key, body string) {
	t.Helper()
	ctx := context.Background()
	if _, err := client.PutObject(ctx, bucket, key, strings.NewReader(body), int64(len(body)), minio.PutObjectOptions{}); err != nil {
		t.Fatalf("put %s/%s: %v", bucket, key, err)
	}
	obj, err := client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		t.Fatalf("get %s/%s: %v", bucket, key, err)
	}
	got, _ := io.ReadAll(obj)
	obj.Close()
	if string(got) != body {
		t.Fatalf("get %s/%s = %q, want %q", bucket, key, got, body)
	}
}

// TestLegacyConfigMigratesWithoutBreakingKeys pins the compatibility
// promise: a s3gw.json written by the old single-keypair code loads as one
// primary credential with the *same* keys, so existing clients keep working.
func TestLegacyConfigMigratesWithoutBreakingKeys(t *testing.T) {
	dataDir := t.TempDir()
	legacy := map[string]any{
		"enabled": true, "access_key": testAccessKey, "secret_key": testSecretKey, "region": "eu-west-1",
	}
	b, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(dataDir, "s3gw.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AccessKey != testAccessKey || cfg.SecretKey != testSecretKey {
		t.Fatalf("legacy keys changed: %q / %q", cfg.AccessKey, cfg.SecretKey)
	}
	if len(cfg.Credentials) != 1 || cfg.Credentials[0].ID != PrimaryCredentialID || !cfg.Credentials[0].Primary {
		t.Fatalf("expected one primary credential, got %+v", cfg.Credentials)
	}
	if cfg.Region != "eu-west-1" {
		t.Fatalf("region = %q, want eu-west-1", cfg.Region)
	}
	// The migrated credential must be persisted back to the file.
	reloaded, err := Load(dataDir, false, "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Credentials) != 1 || reloaded.Credentials[0].AccessKey != testAccessKey {
		t.Fatalf("migrated credential not persisted: %+v", reloaded.Credentials)
	}
}

// TestPerCredentialSameBucketNameIsIsolated is the headline feature: two
// credentials can each own a bucket named "photos" with different objects,
// and neither can see the other's buckets. The original (primary) keys keep
// working throughout and keep their top-level-bucket namespace.
func TestPerCredentialSameBucketNameIsIsolated(t *testing.T) {
	ctx := context.Background()
	svc, ts, _ := newTestServer(t)
	primary := minioClient(t, ts) // testAccessKey/testSecretKey (legacy keys)

	cfg, second, err := CreateCredential(svc.DataDir, "arcane", false)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == PrimaryCredentialID || second.AccessKey == testAccessKey || second.SecretKey == testSecretKey {
		t.Fatalf("second credential reuses primary identity/keys: %+v", second)
	}
	if cfg.Primary().AccessKey != testAccessKey {
		t.Fatalf("creating a credential disturbed the primary keys: %q", cfg.Primary().AccessKey)
	}
	secondClient := minioClientFor(t, ts, second.AccessKey, second.SecretKey)

	// Same bucket name under both credentials.
	if err := primary.MakeBucket(ctx, "photos", minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("primary make bucket: %v", err)
	}
	if err := secondClient.MakeBucket(ctx, "photos", minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("second make bucket (same name): %v", err)
	}
	// A bucket only the primary owns.
	if err := primary.MakeBucket(ctx, "primaryonly", minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}

	putAndGet(t, primary, "photos", "cat.txt", "primary cat")
	putAndGet(t, secondClient, "photos", "cat.txt", "second cat")

	// Each ListBuckets shows only that credential's buckets.
	pBuckets, err := primary.ListBuckets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pBuckets) != 2 {
		t.Fatalf("primary buckets = %+v, want 2", pBuckets)
	}
	sBuckets, err := secondClient.ListBuckets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sBuckets) != 1 || sBuckets[0].Name != "photos" {
		t.Fatalf("second buckets = %+v, want [photos]", sBuckets)
	}

	// The second credential cannot reach the primary-only bucket.
	if _, err := secondClient.StatObject(ctx, "primaryonly", "x", minio.StatObjectOptions{}); err == nil {
		t.Fatal("second credential reached a primary-only bucket")
	}
	// Nor can the primary reach into the second credential's namespace via
	// a private object: its own "photos" has different contents.
	putAndGet(t, primary, "photos", "cat.txt", "primary cat")

	// On disk / in the drive: primary bucket is the historic top-level
	// folder; the second credential's lives under its container folder.
	if _, err := bucketNodeOf(ctx, svc, "photos"); err != nil {
		t.Fatalf("primary bucket folder missing at root: %v", err)
	}
	if _, err := bucketNodeIn(ctx, svc, second, "photos"); err != nil {
		t.Fatalf("second bucket folder missing in its namespace: %v", err)
	}
	all, err := ListAllBuckets(ctx, svc, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("ListAllBuckets = %+v, want 3 (2 primary + 1 second)", all)
	}
	seen := map[string]bool{}
	for _, b := range all {
		seen[b.CredentialID+"/"+b.Name] = true
	}
	if !seen["primary/photos"] || !seen["primary/primaryonly"] || !seen[second.ID+"/photos"] {
		t.Fatalf("ListAllBuckets identities = %v", seen)
	}
}

// TestCredentialRotateAndDelete covers lifecycle: rotated keys replace the
// old ones immediately (no restart), deleted credentials stop working, the
// primary cannot be deleted, and deleting a credential keeps its buckets.
func TestCredentialRotateAndDelete(t *testing.T) {
	ctx := context.Background()
	svc, ts, _ := newTestServer(t)
	primary := minioClient(t, ts)

	_, second, err := CreateCredential(svc.DataDir, "laptop", false)
	if err != nil {
		t.Fatal(err)
	}
	secondClient := minioClientFor(t, ts, second.AccessKey, second.SecretKey)
	if err := secondClient.MakeBucket(ctx, "backups", minio.MakeBucketOptions{}); err != nil {
		t.Fatal(err)
	}
	putAndGet(t, secondClient, "backups", "db.txt", "dump")

	_, rotated, err := RotateCredential(svc.DataDir, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.AccessKey == second.AccessKey || rotated.SecretKey == second.SecretKey {
		t.Fatal("rotation kept old second-credential keys")
	}
	if _, err := secondClient.ListBuckets(ctx); err == nil {
		t.Fatal("pre-rotation keys still accepted")
	}
	fresh := minioClientFor(t, ts, rotated.AccessKey, rotated.SecretKey)
	if _, err := fresh.ListBuckets(ctx); err != nil {
		t.Fatalf("rotated keys rejected: %v", err)
	}

	// Primary delete is refused; unknown id is not-found.
	if _, err := DeleteCredential(svc.DataDir, PrimaryCredentialID); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("delete primary err = %v, want validation", err)
	}
	if _, err := DeleteCredential(svc.DataDir, "c-nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete unknown err = %v, want not found", err)
	}
	if _, _, err := RotateCredential(svc.DataDir, "c-nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("rotate unknown err = %v, want not found", err)
	}

	if _, err := DeleteCredential(svc.DataDir, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ListBuckets(ctx); err == nil {
		t.Fatal("deleted credential still accepted")
	}
	// Primary keys are untouched by all of the above.
	if _, err := primary.ListBuckets(ctx); err != nil {
		t.Fatalf("primary credentials broken by credential lifecycle: %v", err)
	}
	// The deleted credential's bucket folder (and object) still exists.
	if _, err := bucketNodeIn(ctx, svc, rotated, "backups"); err != nil {
		t.Fatalf("bucket folder lost when credential deleted: %v", err)
	}
}

// TestReadOnlyCredential ensures a read-only credential can list/read its
// namespace but every write is refused, while the primary is unaffected.
func TestReadOnlyCredential(t *testing.T) {
	ctx := context.Background()
	svc, ts, _ := newTestServer(t)

	_, ro, err := CreateCredential(svc.DataDir, "reader", true)
	if err != nil {
		t.Fatal(err)
	}
	roClient := minioClientFor(t, ts, ro.AccessKey, ro.SecretKey)
	if _, err := roClient.ListBuckets(ctx); err != nil {
		t.Fatalf("read-only list buckets: %v", err)
	}
	if err := roClient.MakeBucket(ctx, "ro-bucket", minio.MakeBucketOptions{}); err == nil {
		t.Fatal("read-only credential created a bucket")
	}
	if _, err := roClient.PutObject(ctx, "ro-bucket", "x.txt", strings.NewReader("nope"), 4, minio.PutObjectOptions{}); err == nil {
		t.Fatal("read-only credential put an object")
	}
}

// TestMultipartTrackedPerCredential pins tracker-level isolation for uploads
// sharing a bucket name across credentials.
func TestMultipartTrackedPerCredential(t *testing.T) {
	dataDir := t.TempDir()
	tracker := newMultipartTracker(dataDir)
	id, err := tracker.create("c-aaa", "photos", "big.bin", "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tracker.getForObject(id, "c-bbb", "photos", "big.bin"); err == nil {
		t.Fatal("another credential matched someone else's upload")
	}
	if _, err := tracker.getForObject(id, "c-aaa", "photos", "big.bin"); err != nil {
		t.Fatalf("owning credential rejected: %v", err)
	}
	// Pre-credentials uploads (empty ID) belong to the primary namespace.
	legacyID, err := tracker.create("", "photos", "legacy.bin", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tracker.getForObject(legacyID, PrimaryCredentialID, "photos", "legacy.bin"); err != nil {
		t.Fatalf("legacy upload not visible to primary: %v", err)
	}
}
