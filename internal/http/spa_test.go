package httpserver

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSPAHandlerCacheHeaders(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"index.html":           `<!doctype html><html><head><meta name="nimbus-build" content="test-build"></head><body>app</body></html>`,
		"assets/index-abc.js":  `console.log("asset")`,
		"sw.js":                `self.addEventListener("install", () => {});`,
		"manifest.webmanifest": `{"name":"Nimbus"}`,
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	handler := spaHandler(dir)

	cases := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   string
		wantCache  string
		wantType   string
	}{
		{name: "root", path: "/", wantStatus: http.StatusOK, wantBody: "app", wantCache: "no-store"},
		{name: "index", path: "/index.html", wantStatus: http.StatusOK, wantBody: "app", wantCache: "no-store"},
		{name: "spa route", path: "/drive/some/folder", wantStatus: http.StatusOK, wantBody: "app", wantCache: "no-store"},
		{name: "hashed asset", path: "/assets/index-abc.js", wantStatus: http.StatusOK, wantBody: "asset", wantCache: "immutable"},
		{name: "missing asset", path: "/assets/index-old.js", wantStatus: http.StatusNotFound, wantBody: "404", wantCache: ""},
		{name: "service worker", path: "/sw.js", wantStatus: http.StatusOK, wantBody: "install", wantCache: "no-cache"},
		{name: "manifest", path: "/manifest.webmanifest", wantStatus: http.StatusOK, wantBody: "Nimbus", wantCache: "no-cache", wantType: "application/manifest+json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Fatalf("body %q does not contain %q", rec.Body.String(), tc.wantBody)
			}
			if tc.wantType != "" && rec.Header().Get("Content-Type") != tc.wantType {
				t.Fatalf("Content-Type = %q, want %q", rec.Header().Get("Content-Type"), tc.wantType)
			}
			gotCache := rec.Header().Get("Cache-Control")
			if tc.wantCache == "" {
				return
			}
			if !strings.Contains(gotCache, tc.wantCache) {
				t.Fatalf("Cache-Control = %q, want it to contain %q", gotCache, tc.wantCache)
			}
		})
	}
}
