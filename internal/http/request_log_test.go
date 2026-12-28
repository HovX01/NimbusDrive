package httpserver

import (
	"bytes"
	"context"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/store/sqlite"
)

type logTestBlobs struct{ backupTestBlobs }

func (b logTestBlobs) UploadPart(ctx context.Context, channel int64, _ int, id string, r io.Reader, size int64) (int, error) {
	log.Printf("telegram upload %s.part0000", id)
	return b.UploadDocument(ctx, channel, id, "", r, size)
}

func TestUploadLogsReceiptBeforeStorage(t *testing.T) {
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "upload.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.EnsureRoot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := &Server{svc: &app.Services{Nodes: store, Parts: store, Blobs: logTestBlobs{}}}
	var body, out bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "private.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, "secret"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	defer log.SetOutput(log.Writer())
	log.SetOutput(&out)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/files/upload", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Request-ID", "test-upload")
	rec := httptest.NewRecorder()
	middleware.RequestID(http.HandlerFunc(s.upload)).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	node, err := store.FindChildByName(t.Context(), "root", "private.txt")
	if err != nil {
		t.Fatal(err)
	}
	logs := out.String()
	receipt := strings.Index(logs, `nimbus received: request="test-upload" bytes=6 receive=`)
	telegram := strings.Index(logs, "telegram upload "+node.ID+".part0000")
	done := strings.Index(logs, "nimbus upload "+node.ID+`: request="test-upload" receive=`)
	if receipt < 0 || telegram <= receipt || done <= telegram || !strings.Contains(logs, " storage=") ||
		!strings.Contains(logs, " total=") || strings.Contains(logs, "private.txt") || strings.Contains(logs, "secret") {
		t.Fatalf("unexpected upload log: %s", logs)
	}
}

func TestRequestLoggerSkipsOnlyHealthyProbes(t *testing.T) {
	var out bytes.Buffer
	logger := middleware.RequestLogger(requestLogFormatter{&middleware.DefaultLogFormatter{
		Logger: log.New(&out, "", 0), NoColor: true,
	}})
	for _, tc := range []struct {
		method, path string
		status       int
		logged       bool
	}{
		{"GET", "/health", 200, false},
		{"GET", "/health?probe=1", 200, false},
		{"GET", "/health", 503, true},
		{"POST", "/health", 405, true},
		{"GET", "/health/details", 200, true},
	} {
		out.Reset()
		rec := httptest.NewRecorder()
		logger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
		})).ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status || (out.Len() > 0) != tc.logged {
			t.Errorf("%s %s: status %d, log %q", tc.method, tc.path, rec.Code, out.String())
		}
	}
}
