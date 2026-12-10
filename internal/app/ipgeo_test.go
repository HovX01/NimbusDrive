package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func gzipAsset(t *testing.T, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func geoTestServer(t *testing.T, gzBody []byte, sum string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/dbip-city-lite.geoc.gz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(gzBody)
	})
	mux.HandleFunc("/checksums.txt", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "%s  dbip-city-lite.geoc.gz\n", sum)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestIPGeoServiceLookupWithoutDatabase(t *testing.T) {
	svc := NewIPGeoService(t.TempDir(), "", "")
	if svc.Ready() {
		t.Fatal("must not be ready without databases")
	}
	if _, ok := svc.Lookup(context.Background(), "8.8.8.8"); ok {
		t.Fatal("lookup without database must miss")
	}
}

func TestIPGeoDownloadChecksumOK(t *testing.T) {
	gzBody := gzipAsset(t, "fake-geoc-content")
	sum := sha256.Sum256(gzBody)
	srv := geoTestServer(t, gzBody, hex.EncodeToString(sum[:]))
	dir := t.TempDir()
	svc := NewIPGeoService(dir, "", "")
	dest := filepath.Join(dir, "out.geoc")
	if err := svc.downloadAsset(context.Background(), srv.URL+"/dbip-city-lite.geoc.gz", dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "fake-geoc-content" {
		t.Fatalf("decompressed content = %q", got)
	}
}

func TestIPGeoDownloadChecksumMismatchRejected(t *testing.T) {
	gzBody := gzipAsset(t, "fake-geoc-content")
	srv := geoTestServer(t, gzBody, "0000000000000000000000000000000000000000000000000000000000000000")
	dir := t.TempDir()
	svc := NewIPGeoService(dir, "", "")
	dest := filepath.Join(dir, "out.geoc")
	if err := svc.downloadAsset(context.Background(), srv.URL+"/dbip-city-lite.geoc.gz", dest); err == nil {
		t.Fatal("checksum mismatch must be rejected")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("dest must not exist after rejected download, stat err = %v", err)
	}
}

// TestIPGeoServiceRealDB is an opt-in smoke test against real ip2geo
// databases: set NIMBUS_IP2GEO_TEST_DIR to a directory containing
// dbip-city-lite.geoc and/or dbip-asn-lite.mmdb (see RefreshAsync URLs).
func TestIPGeoServiceRealDB(t *testing.T) {
	dir := os.Getenv("NIMBUS_IP2GEO_TEST_DIR")
	if dir == "" {
		t.Skip("set NIMBUS_IP2GEO_TEST_DIR to run against real databases")
	}
	svc := NewIPGeoService(dir, "", "")
	if err := svc.LoadExisting(); err != nil {
		t.Fatal(err)
	}
	if !svc.Ready() {
		t.Fatal("service not ready after LoadExisting")
	}
	info, ok := svc.Lookup(context.Background(), "8.8.8.8")
	if !ok {
		t.Fatal("8.8.8.8 lookup missed")
	}
	t.Logf("8.8.8.8 -> %+v", info)
	if info.CountryCode != "US" {
		t.Fatalf("8.8.8.8 country = %q, want US", info.CountryCode)
	}
	if _, ok := svc.Lookup(context.Background(), "192.168.1.1"); ok {
		t.Fatal("private IP must not be looked up")
	}
}
