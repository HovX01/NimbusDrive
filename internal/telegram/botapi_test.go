package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

func TestBotAPIUploadDocumentKeepsBackupNameAndCaption(t *testing.T) {
	var filename, caption, content string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bottoken/sendDocument" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		files := r.MultipartForm.File["document"]
		if len(files) != 1 {
			t.Errorf("expected one document, got %d", len(files))
			return
		}
		filename = files[0].Filename
		caption = r.FormValue("caption")
		f, err := files[0].Open()
		if err != nil {
			t.Errorf("open document: %v", err)
			return
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Errorf("read document: %v", err)
			return
		}
		content = string(b)
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
	}))
	defer srv.Close()

	client := NewBotAPI(srv.URL, "token", "123")
	msgID, err := client.UploadDocument(context.Background(), 0,
		"nimbus-db-backup-20261025T143000Z-a1b2c3d4.sqlite",
		"Nimbus database backup | sha256:abc", strings.NewReader("sqlite"), 6)
	if err != nil {
		t.Fatal(err)
	}
	if msgID != 7 {
		t.Fatalf("message id = %d", msgID)
	}
	if filename != "nimbus-db-backup-20261025T143000Z-a1b2c3d4.sqlite" {
		t.Fatalf("filename = %q", filename)
	}
	if !strings.Contains(caption, "Nimbus database backup") {
		t.Fatalf("caption = %q", caption)
	}
	if content != "sqlite" {
		t.Fatalf("content = %q", content)
	}
}

func TestBotAPIUploadPartPreservesRateLimitAndErrorDetails(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		wait   time.Duration
	}{
		{429, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":7}}`, 7 * time.Second},
		{403, `{"ok":false,"error_code":403,"description":"Forbidden"}`, 0},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			client := NewBotAPI(srv.URL, "token", "123")
			_, err := client.UploadPart(context.Background(), 0, 0, "backup", strings.NewReader("data"), 4)
			var limited *domain.RateLimitError
			isLimited := errors.As(err, &limited)
			if err == nil || isLimited != (tc.wait > 0) {
				t.Fatalf("error classification: %v", err)
			}
			if isLimited && limited.RetryAfter != tc.wait {
				t.Fatalf("retry_after=%v, want %v", limited.RetryAfter, tc.wait)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(tc.status)) {
				t.Fatalf("missing provider details: %v", err)
			}
		})
	}
}

func TestBotAPIUploadPartUsesLegacyNameAndCaption(t *testing.T) {
	var filename, caption string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		files := r.MultipartForm.File["document"]
		if len(files) != 1 {
			t.Errorf("expected one document, got %d", len(files))
			return
		}
		filename = files[0].Filename
		caption = r.FormValue("caption")
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer srv.Close()

	client := NewBotAPI(srv.URL, "token", "123")
	if _, err := client.UploadPart(context.Background(), 0, 2, "node-id", strings.NewReader("chunk"), 5); err != nil {
		t.Fatal(err)
	}
	if filename != "node-id.part0002" {
		t.Fatalf("filename = %q", filename)
	}
	if caption != "nimbus-part:2" {
		t.Fatalf("caption = %q", caption)
	}
}

type gatedReader struct {
	first   []byte
	rest    []byte
	release <-chan struct{}
}

func (g *gatedReader) Read(p []byte) (int, error) {
	if len(g.first) > 0 {
		n := copy(p, g.first)
		g.first = g.first[n:]
		return n, nil
	}
	if len(g.rest) == 0 {
		return 0, io.EOF
	}
	<-g.release
	n := copy(p, g.rest)
	g.rest = g.rest[n:]
	return n, nil
}

// TestBotAPIUploadDocumentStreamsRequestBody verifies that the HTTP request
// starts before the whole input reader has been consumed. Buffering the
// multipart body in memory would block on gatedReader and never reach the
// server.
func TestBotAPIUploadDocumentStreamsRequestBody(t *testing.T) {
	payload := bytes.Repeat([]byte("sqlite-data-"), 128)
	release := make(chan struct{})
	var releaseOnce sync.Once
	openGate := func() { releaseOnce.Do(func() { close(release) }) }

	var (
		gotContentLength int64
		gotRawLength     int64
		gotFilename      string
		gotCaption       string
		gotBody          []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotContentLength = r.ContentLength
		if len(r.TransferEncoding) != 0 {
			t.Errorf("unexpected transfer encoding %v", r.TransferEncoding)
		}
		head := make([]byte, 64)
		n, err := io.ReadFull(r.Body, head)
		if err != nil {
			t.Errorf("read first body bytes: %v", err)
			openGate()
			return
		}
		openGate()
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head[:n]), r.Body))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		files := r.MultipartForm.File["document"]
		if len(files) != 1 {
			t.Errorf("expected one document, got %d", len(files))
			return
		}
		gotFilename = files[0].Filename
		gotCaption = r.FormValue("caption")
		gotRawLength = files[0].Size
		f, err := files[0].Open()
		if err != nil {
			t.Errorf("open document: %v", err)
			return
		}
		defer f.Close()
		gotBody, err = io.ReadAll(f)
		if err != nil {
			t.Errorf("read document: %v", err)
			return
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":11}}`)
	}))
	defer srv.Close()

	reader := &gatedReader{first: payload[:128], rest: payload[128:], release: release}
	client := NewBotAPI(srv.URL, "token", "123")
	type result struct {
		id  int
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, err := client.UploadDocument(context.Background(), 0, "nimbus.db.enc", "caption", reader, int64(len(payload)))
		done <- result{id: id, err: err}
	}()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.id != 11 {
			t.Fatalf("message id = %d", res.id)
		}
	case <-time.After(2 * time.Second):
		openGate()
		res := <-done
		t.Fatalf("upload buffered the body instead of streaming it: id=%d err=%v", res.id, res.err)
	}
	defer openGate()
	if gotContentLength <= int64(len(payload)) {
		t.Fatalf("Content-Length = %d, want multipart overhead over %d bytes", gotContentLength, len(payload))
	}
	if gotRawLength != int64(len(payload)) {
		t.Fatalf("document size = %d, want %d", gotRawLength, len(payload))
	}
	if !bytes.Equal(gotBody, payload) {
		t.Fatal("streamed document content mismatch")
	}
	if gotFilename != "nimbus.db.enc" || gotCaption != "caption" {
		t.Fatalf("filename=%q caption=%q", gotFilename, gotCaption)
	}
}

func TestBotAPIManySimultaneousUploads(t *testing.T) {
	const n = 8
	started := make(chan struct{}, n)
	release := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer srv.Close()
	defer open()

	client := NewBotAPI(srv.URL, "token", "123")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, n)
	for i := range n {
		go func() {
			_, err := client.UploadPart(ctx, 0, i, "backup", strings.NewReader("data"), 4)
			done <- err
		}()
	}
	for range n {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("simultaneous Bot API uploads were serialized")
		}
	}
	open()
	for range n {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestBotAPIUploadDocumentRateLimitHeaderFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"description":"Too Many Requests"}`)
	}))
	defer srv.Close()

	client := NewBotAPI(srv.URL, "token", "123")
	_, err := client.UploadDocument(context.Background(), 0, "nimbus.db.enc", "", strings.NewReader("data"), 4)
	var limited *domain.RateLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("error = %v, want RateLimitError", err)
	}
	if limited.RetryAfter != 9*time.Second {
		t.Fatalf("retry_after = %s, want 9s", limited.RetryAfter)
	}
}

func TestBotAPIUploadDocumentRateLimitPlainResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Retry-After", "12")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "slow down")
	}))
	defer srv.Close()

	client := NewBotAPI(srv.URL, "token", "123")
	_, err := client.UploadDocument(context.Background(), 0, "nimbus.db.enc", "", strings.NewReader("data"), 4)
	var limited *domain.RateLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("error = %v, want RateLimitError", err)
	}
	if limited.RetryAfter != 12*time.Second {
		t.Fatalf("retry_after = %s, want 12s", limited.RetryAfter)
	}
}
