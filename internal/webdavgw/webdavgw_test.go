package webdavgw

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
	"github.com/vrc/nimbus/internal/store/sqlite"
)

const (
	primaryAccess = "nimbusprimarytest"
	primarySecret = "nimbusprimarysecretforunittests"
	writerAccess  = "nimbuswritertest"
	writerSecret  = "nimbuswritersecretforunittests"
	readAccess    = "nimbusreadertest"
	readSecret    = "nimbusreadersecretforunittests"
)

type fakeBlobs struct {
	mu     sync.Mutex
	msgs   map[int64]map[int][]byte
	nextID int
}

func newFakeBlobs() *fakeBlobs {
	return &fakeBlobs{msgs: map[int64]map[int][]byte{1: {}}}
}

func (b *fakeBlobs) EnsureStorageChannel(context.Context) (int64, error) { return 1, nil }

func (b *fakeBlobs) UploadPart(_ context.Context, channelID int64, _ int, _ string, r io.Reader, _ int64) (int, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	store := b.msgs[channelID]
	if store == nil {
		store = map[int][]byte{}
		b.msgs[channelID] = store
	}
	store[b.nextID] = data
	return b.nextID, nil
}

func (b *fakeBlobs) UploadDocument(ctx context.Context, channelID int64, _, _ string, r io.Reader, size int64) (int, error) {
	return b.UploadPart(ctx, channelID, 1, "backup", r, size)
}

func (b *fakeBlobs) DownloadPart(_ context.Context, channelID int64, messageID int, w io.Writer) error {
	b.mu.Lock()
	data := b.msgs[channelID][messageID]
	b.mu.Unlock()
	if data == nil {
		return fmt.Errorf("missing part %d", messageID)
	}
	_, err := w.Write(data)
	return err
}

func (b *fakeBlobs) DeleteMessages(_ context.Context, channelID int64, ids []int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		delete(b.msgs[channelID], id)
	}
	return nil
}

type countingNodes struct {
	domain.NodeRepository
	get  atomic.Int64
	find atomic.Int64
	list atomic.Int64
}

func (c *countingNodes) Get(ctx context.Context, id string) (domain.Node, error) {
	c.get.Add(1)
	return c.NodeRepository.Get(ctx, id)
}

func (c *countingNodes) FindChildByName(ctx context.Context, parentID, name string) (domain.Node, error) {
	c.find.Add(1)
	return c.NodeRepository.FindChildByName(ctx, parentID, name)
}

func (c *countingNodes) ListChildren(ctx context.Context, parentID string) ([]domain.Node, error) {
	c.list.Add(1)
	return c.NodeRepository.ListChildren(ctx, parentID)
}

func (c *countingNodes) reset() {
	c.get.Store(0)
	c.find.Store(0)
	c.list.Store(0)
}

func newTestServer(t *testing.T) (*httptest.Server, *app.Services) {
	t.Helper()
	ts, svc, _ := newTestServerWithCounter(t)
	return ts, svc
}

func newTestServerWithCounter(t *testing.T) (*httptest.Server, *app.Services, *countingNodes) {
	t.Helper()
	dataDir := t.TempDir()
	store, err := sqlite.Open("sqlite://" + filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := store.EnsureRoot(context.Background()); err != nil {
		t.Fatalf("ensure root: %v", err)
	}
	counter := &countingNodes{NodeRepository: store}
	svc := &app.Services{
		Nodes:         counter,
		Parts:         store,
		Blobs:         newFakeBlobs(),
		DataDir:       dataDir,
		ChunkSize:     8 << 20,
		UploadWorkers: 2,
	}
	cfg := s3gw.Config{
		Enabled:   true,
		AccessKey: primaryAccess,
		SecretKey: primarySecret,
		Region:    "us-east-1",
		Credentials: []s3gw.Credential{
			{ID: s3gw.PrimaryCredentialID, Label: "Primary", AccessKey: primaryAccess, SecretKey: primarySecret, Primary: true},
			{ID: "c-writer", Label: "Writer", AccessKey: writerAccess, SecretKey: writerSecret},
			{ID: "c-reader", Label: "Reader", AccessKey: readAccess, SecretKey: readSecret, ReadOnly: true},
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "s3gw.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	gateway, err := New(svc, dataDir)
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	ts := httptest.NewServer(gateway.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = store.Close()
	})
	return ts, svc, counter
}

func seedFile(t *testing.T, svc *app.Services, credentialID, name, content string) {
	t.Helper()
	ctx := context.Background()
	container, err := svc.Mkdir(ctx, "root", ".s3-"+credentialID)
	if err != nil {
		t.Fatalf("seed container: %v", err)
	}
	staged, err := svc.StageObject(ctx, container.ID, "seed-"+name, "text/plain", strings.NewReader(content))
	if err != nil {
		t.Fatalf("seed stage: %v", err)
	}
	if err := svc.Nodes.Replace(ctx, staged.ID, name); err != nil {
		t.Fatalf("seed publish: %v", err)
	}
}

func request(t *testing.T, ts *httptest.Server, method, path, body, access, secret string, headers map[string]string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if access != "" {
		req.SetBasicAuth(access, secret)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWebDAVRoundTrip(t *testing.T) {
	ts, _ := newTestServer(t)

	resp := request(t, ts, http.MethodOptions, "/", "", "", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated OPTIONS status = %d, want 401", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); !strings.HasPrefix(got, "Basic ") {
		t.Fatalf("WWW-Authenticate = %q", got)
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodOptions, "/", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OPTIONS status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("DAV"); !strings.Contains(got, "1") || !strings.Contains(got, "2") {
		t.Fatalf("DAV header = %q", got)
	}
	resp.Body.Close()

	resp = request(t, ts, "MKCOL", "/docs", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodPut, "/docs/hello.txt", "hello world", primaryAccess, primarySecret, map[string]string{"Content-Type": "text/plain"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	firstETag := resp.Header.Get("ETag")
	resp.Body.Close()
	if firstETag == "" {
		t.Fatal("PUT did not return an ETag")
	}

	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != firstETag {
		t.Fatalf("GET ETag = %q, want PUT ETag %q", got, firstETag)
	}
	if got := readBody(t, resp); got != "hello world" {
		t.Fatalf("GET body = %q", got)
	}

	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, map[string]string{"If-None-Match": firstETag})
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", resp.StatusCode)
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodHead, "/docs/hello.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK || resp.ContentLength != 11 {
		t.Fatalf("HEAD status=%d length=%d", resp.StatusCode, resp.ContentLength)
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, map[string]string{"Range": "bytes=0-4"})
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("range GET status = %d", resp.StatusCode)
	}
	if got := readBody(t, resp); got != "hello" {
		t.Fatalf("range GET body = %q", got)
	}

	resp = request(t, ts, "PROPFIND", "/docs/", "", primaryAccess, primarySecret, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	propfindBody := readBody(t, resp)
	if !strings.Contains(propfindBody, "hello.txt") {
		t.Fatalf("PROPFIND missing child: %s", propfindBody)
	}
	if !strings.Contains(propfindBody, strings.Trim(firstETag, `"`)) {
		t.Fatalf("PROPFIND did not expose file ETag %s: %s", firstETag, propfindBody)
	}

	// Dead properties are not persisted; x/net/webdav reports 403 per property
	// inside a 207 MultiStatus.
	proppatch := `<?xml version="1.0" encoding="utf-8"?>
<D:propertyupdate xmlns:D="DAV:" xmlns:N="urn:nimbus">
  <D:set><D:prop><N:color>blue</N:color></D:prop></D:set>
</D:propertyupdate>`
	resp = request(t, ts, "PROPPATCH", "/docs/hello.txt", proppatch, primaryAccess, primarySecret, map[string]string{"Content-Type": "application/xml"})
	isMultiStatus := resp.StatusCode == http.StatusMultiStatus
	proppatchBody := readBody(t, resp)
	if !isMultiStatus {
		t.Fatalf("PROPPATCH status = %d, want 207, body=%s", resp.StatusCode, proppatchBody)
	}
	if !strings.Contains(proppatchBody, "403") && !strings.Contains(proppatchBody, "Forbidden") {
		t.Fatalf("PROPPATCH did not refuse the dead property: %s", proppatchBody)
	}

	resp = request(t, ts, http.MethodPut, "/docs/hello.txt", "replaced", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("overwrite PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	secondETag := resp.Header.Get("ETag")
	resp.Body.Close()
	if secondETag == "" || secondETag == firstETag {
		t.Fatalf("overwrite ETag = %q (first %q)", secondETag, firstETag)
	}
	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overwritten GET status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != secondETag {
		t.Fatalf("overwritten GET ETag = %q, want %q", got, secondETag)
	}
	if got := readBody(t, resp); got != "replaced" {
		t.Fatalf("overwritten GET body = %q", got)
	}

	// A chunked PUT (no Content-Length) must still retain its Content-Type.
	chunkReq, err := http.NewRequest(http.MethodPut, ts.URL+"/chunked.txt", io.NopCloser(strings.NewReader("chunked body")))
	if err != nil {
		t.Fatal(err)
	}
	chunkReq.ContentLength = -1
	chunkReq.SetBasicAuth(primaryAccess, primarySecret)
	chunkReq.Header.Set("Content-Type", "text/plain; charset=utf-8")
	resp, err = http.DefaultClient.Do(chunkReq)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("chunked PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/chunked.txt", "", primaryAccess, primarySecret, nil)
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("chunked GET Content-Type = %q", got)
	}
	if got := readBody(t, resp); got != "chunked body" {
		t.Fatalf("chunked GET body = %q", got)
	}

	resp = request(t, ts, http.MethodPut, "/empty.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("empty PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/empty.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK || readBody(t, resp) != "" {
		t.Fatalf("empty GET status = %d", resp.StatusCode)
	}

	resp = request(t, ts, "COPY", "/docs/hello.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/docs/copy.txt"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("COPY status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/docs/copy.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "replaced" {
		t.Fatalf("copied GET body = %q", got)
	}

	resp = request(t, ts, "MOVE", "/docs/copy.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/renamed.txt"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MOVE status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/renamed.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "replaced" {
		t.Fatalf("moved GET body = %q", got)
	}

	// COPY and MOVE must reject overlapping source/destination paths.
	for _, tc := range []struct {
		method, src, dst string
	}{
		{"COPY", "/docs", "/docs/inside"},
		{"COPY", "/docs/hello.txt", "/docs"},
		{"MOVE", "/docs/hello.txt", "/docs"},
	} {
		resp = request(t, ts, tc.method, tc.src, "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + tc.dst})
		body := readBody(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s -> %s status = %d, want 403, body=%s", tc.method, tc.src, tc.dst, resp.StatusCode, body)
		}
	}
	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "replaced" {
		t.Fatalf("source after rejected overlap changed: %q", got)
	}

	// Directory COPY is recursive; its hints also verify every copied file.
	resp = request(t, ts, "COPY", "/docs", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/docs-copy"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("directory COPY status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/docs-copy/hello.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "replaced" {
		t.Fatalf("directory COPY child body = %q", got)
	}
	resp = request(t, ts, http.MethodDelete, "/docs-copy", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("directory COPY cleanup status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// MOVE without an Overwrite header must replace the destination.
	for _, tc := range []struct{ path, body string }{{"/a.txt", "a"}, {"/b.txt", "b"}} {
		resp = request(t, ts, http.MethodPut, tc.path, tc.body, primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("setup PUT %s status = %d", tc.path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp = request(t, ts, "MOVE", "/a.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/b.txt"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("overwrite MOVE status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/b.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "a" {
		t.Fatalf("overwrite MOVE body = %q", got)
	}

	// Explicit Overwrite: F must keep the destination and source untouched.
	for _, tc := range []struct{ path, body string }{{"/c.txt", "c"}, {"/d.txt", "d"}} {
		resp = request(t, ts, http.MethodPut, tc.path, tc.body, primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("setup PUT %s status = %d", tc.path, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp = request(t, ts, "MOVE", "/c.txt", "", primaryAccess, primarySecret, map[string]string{
		"Destination": ts.URL + "/d.txt",
		"Overwrite":   "F",
	})
	if resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("MOVE Overwrite:F status = %d, want 412", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/c.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "c" {
		t.Fatalf("source after refused MOVE = %q", got)
	}
	resp = request(t, ts, http.MethodGet, "/d.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "d" {
		t.Fatalf("destination after refused MOVE = %q", got)
	}

	// Moving a collection across parents keeps its children.
	resp = request(t, ts, "MKCOL", "/move-src", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL move-src status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodPut, "/move-src/kid.txt", "kid", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT move-src child status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, "MOVE", "/move-src", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/moved-dir"})
	if resp.StatusCode != http.StatusCreated {
		body := readBody(t, resp)
		t.Fatalf("directory MOVE status = %d, body=%s", resp.StatusCode, body)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/moved-dir/kid.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "kid" {
		t.Fatalf("moved collection child = %q", got)
	}

	resp = request(t, ts, http.MethodDelete, "/docs", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/docs/hello.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET deleted status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWebDAVLockAndReadOnly(t *testing.T) {
	ts, svc := newTestServer(t)
	seedFile(t, svc, "c-reader", "locked.txt", "unlocked")

	resp := request(t, ts, http.MethodPut, "/locked.txt", "locked", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	lockBody := `<?xml version="1.0" encoding="utf-8"?>
<D:lockinfo xmlns:D="DAV:">
  <D:lockscope><D:exclusive/></D:lockscope>
  <D:locktype><D:write/></D:locktype>
  <D:owner>test</D:owner>
</D:lockinfo>`
	resp = request(t, ts, "LOCK", "/locked.txt", lockBody, primaryAccess, primarySecret, map[string]string{"Content-Type": "application/xml", "Timeout": "Second-3600"})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("LOCK status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	token := resp.Header.Get("Lock-Token")
	resp.Body.Close()
	if token == "" {
		t.Fatal("LOCK did not return a Lock-Token")
	}

	resp = request(t, ts, http.MethodPut, "/locked.txt", "blocked", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusLocked {
		t.Fatalf("locked PUT status = %d, want 423", resp.StatusCode)
	}
	resp.Body.Close()

	resp = request(t, ts, "UNLOCK", "/locked.txt", "", primaryAccess, primarySecret, map[string]string{"Lock-Token": token})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("UNLOCK status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodPut, "/locked.txt", "unlocked", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PUT after unlock status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	// A read-only credential may read but not write.
	resp = request(t, ts, "PROPFIND", "/", "", readAccess, readSecret, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("read-only PROPFIND status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	if body := readBody(t, resp); !strings.Contains(body, "locked.txt") {
		t.Fatalf("read-only PROPFIND missing file: %s", body)
	}
	resp = request(t, ts, http.MethodGet, "/locked.txt", "", readAccess, readSecret, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read-only GET status = %d", resp.StatusCode)
	}
	if got := readBody(t, resp); got != "unlocked" {
		t.Fatalf("read-only GET body = %q", got)
	}
	resp = request(t, ts, http.MethodPost, "/locked.txt", "", readAccess, readSecret, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read-only POST status = %d", resp.StatusCode)
	}
	if got := readBody(t, resp); got != "unlocked" {
		t.Fatalf("read-only POST body = %q", got)
	}
	resp = request(t, ts, http.MethodPut, "/denied.txt", "nope", readAccess, readSecret, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only PUT status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodDelete, "/locked.txt", "", readAccess, readSecret, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only DELETE status = %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWebDAVCredentialNamespaceIsolation(t *testing.T) {
	ts, _ := newTestServer(t)

	// The extra credential has a virtual empty root before its first write.
	resp := request(t, ts, "PROPFIND", "/", "", writerAccess, writerSecret, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("fresh writer PROPFIND status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/secret.txt", "", writerAccess, writerSecret, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("fresh writer GET status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodPut, "/secret.txt", "writer-only", writerAccess, writerSecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("writer PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodGet, "/secret.txt", "", writerAccess, writerSecret, nil)
	if got := readBody(t, resp); got != "writer-only" {
		t.Fatalf("writer GET body = %q", got)
	}

	for _, path := range []string{"/secret.txt", "/.s3-c-writer/secret.txt"} {
		resp = request(t, ts, http.MethodGet, path, "", primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("primary GET %s status = %d, want 404", path, resp.StatusCode)
		}
		resp.Body.Close()
	}

	resp = request(t, ts, "PROPFIND", "/", "", primaryAccess, primarySecret, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("primary PROPFIND status = %d", resp.StatusCode)
	}
	body := readBody(t, resp)
	if strings.Contains(body, ".s3-c-writer") || strings.Contains(body, "secret.txt") {
		t.Fatalf("primary namespace leaked writer content: %s", body)
	}

	// Primary credentials cannot create or move into reserved namespace folders.
	resp = request(t, ts, "MKCOL", "/.s3-hijack", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusNoContent {
		t.Fatalf("primary MKCOL reserved path succeeded: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodPut, "/.s3-hijack", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("primary PUT reserved path status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()

	resp = request(t, ts, http.MethodPut, "/keep.txt", "keep", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("primary PUT status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, "MOVE", "/keep.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/.s3-c-writer/stolen.txt"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("primary MOVE into reserved namespace status = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodGet, "/keep.txt", "", primaryAccess, primarySecret, nil)
	if got := readBody(t, resp); got != "keep" {
		t.Fatalf("source changed after refused MOVE: %q", got)
	}
}

func TestWebDAVPropfindUsesRequestCache(t *testing.T) {
	ts, _, counter := newTestServerWithCounter(t)

	resp := request(t, ts, "MKCOL", "/dir", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	for name, body := range map[string]string{"a.txt": "alpha", "b.txt": "beta"} {
		resp = request(t, ts, http.MethodPut, "/dir/"+name, body, primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT %s status = %d, body=%s", name, resp.StatusCode, readBody(t, resp))
		}
		resp.Body.Close()
	}

	counter.reset()
	resp = request(t, ts, "PROPFIND", "/dir/", "", primaryAccess, primarySecret, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	propfindBody := readBody(t, resp)
	if !strings.Contains(propfindBody, "a.txt") || !strings.Contains(propfindBody, "b.txt") {
		t.Fatalf("PROPFIND missing children: %s", propfindBody)
	}
	// One child lookup for /dir and one directory listing. The repeated
	// Stat/OpenFile calls x/net/webdav makes per resource must hit the
	// per-request cache instead of issuing N+1 queries.
	if got := counter.get.Load(); got != 0 {
		t.Fatalf("PROPFIND Node.Get calls = %d, want 0", got)
	}
	if got := counter.find.Load(); got != 1 {
		t.Fatalf("PROPFIND FindChildByName calls = %d, want 1", got)
	}
	if got := counter.list.Load(); got != 1 {
		t.Fatalf("PROPFIND ListChildren calls = %d, want 1", got)
	}
}

func TestWebDAVCopyMoveSamePathViaTrailingSlashRejected(t *testing.T) {
	ts, _ := newTestServer(t)
	resp := request(t, ts, http.MethodPut, "/same.txt", "keep-me", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	for _, method := range []string{"COPY", "MOVE"} {
		resp = request(t, ts, method, "/same.txt", "", primaryAccess, primarySecret,
			map[string]string{"Destination": ts.URL + "/same.txt/"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s same resource (trailing slash) status = %d, body=%s", method, resp.StatusCode, readBody(t, resp))
		}
		resp.Body.Close()
	}
	resp = request(t, ts, http.MethodGet, "/same.txt", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusOK || readBody(t, resp) != "keep-me" {
		t.Fatalf("source changed after rejected COPY/MOVE: status=%d", resp.StatusCode)
	}
}

func TestWebDAVPutAndMkcolUseRequestCache(t *testing.T) {
	ts, _, counter := newTestServerWithCounter(t)

	counter.reset()
	resp := request(t, ts, http.MethodPut, "/first.txt", "one", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	// Handler pre-Stat resolves the target once; openWrite, StageObject, and
	// the publish path reuse that cached result instead of querying again.
	if got := counter.get.Load(); got != 0 {
		t.Fatalf("PUT Node.Get calls = %d, want 0", got)
	}
	if got := counter.find.Load(); got != 1 {
		t.Fatalf("PUT FindChildByName calls = %d, want 1", got)
	}
	if got := counter.list.Load(); got != 0 {
		t.Fatalf("PUT ListChildren calls = %d, want 0", got)
	}

	counter.reset()
	resp = request(t, ts, http.MethodPut, "/first.txt", "two", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("overwrite PUT status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if got := counter.get.Load(); got != 0 {
		t.Fatalf("overwrite PUT Node.Get calls = %d, want 0", got)
	}
	if got := counter.find.Load(); got != 1 {
		t.Fatalf("overwrite PUT FindChildByName calls = %d, want 1", got)
	}

	counter.reset()
	resp = request(t, ts, "MKCOL", "/created", "", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if got := counter.get.Load(); got != 0 {
		t.Fatalf("MKCOL Node.Get calls = %d, want 0", got)
	}
	if got := counter.find.Load(); got != 1 {
		t.Fatalf("MKCOL FindChildByName calls = %d, want 1", got)
	}
	if got := counter.list.Load(); got != 0 {
		t.Fatalf("MKCOL ListChildren calls = %d, want 0", got)
	}
}

func TestWebDAVOverwriteTypeChangesStayFresh(t *testing.T) {
	ts, _ := newTestServer(t)
	put := func(path, body string) {
		t.Helper()
		resp := request(t, ts, http.MethodPut, path, body, primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
			t.Fatalf("PUT %s status = %d, body=%s", path, resp.StatusCode, readBody(t, resp))
		}
		resp.Body.Close()
	}
	mkcol := func(path string) {
		t.Helper()
		resp := request(t, ts, "MKCOL", path, "", primaryAccess, primarySecret, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("MKCOL %s status = %d, body=%s", path, resp.StatusCode, readBody(t, resp))
		}
		resp.Body.Close()
	}
	get := func(path string) (int, string) {
		t.Helper()
		resp := request(t, ts, http.MethodGet, path, "", primaryAccess, primarySecret, nil)
		return resp.StatusCode, readBody(t, resp)
	}

	// COPY file over collection: the overwritten folder must be removed from
	// the per-request cache before the destination file is staged.
	put("/source.txt", "file-over-folder")
	mkcol("/victim")
	put("/victim/old.txt", "old")
	resp := request(t, ts, "COPY", "/source.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/victim"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("COPY file over folder status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if status, body := get("/victim"); status != http.StatusOK || body != "file-over-folder" {
		t.Fatalf("GET overwritten /victim = %d %q", status, body)
	}
	if status, _ := get("/victim/old.txt"); status != http.StatusNotFound {
		t.Fatalf("GET old child status = %d, want 404", status)
	}

	// MOVE file over collection.
	put("/move-source.txt", "file-over-move")
	mkcol("/move-target")
	put("/move-target/old.txt", "old")
	resp = request(t, ts, "MOVE", "/move-source.txt", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/move-target"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("MOVE file over folder status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if status, body := get("/move-target"); status != http.StatusOK || body != "file-over-move" {
		t.Fatalf("GET moved-over /move-target = %d %q", status, body)
	}
	if status, _ := get("/move-source.txt"); status != http.StatusNotFound {
		t.Fatalf("GET moved source status = %d, want 404", status)
	}
	if status, _ := get("/move-target/old.txt"); status != http.StatusNotFound {
		t.Fatalf("GET old moved target child status = %d, want 404", status)
	}

	// COPY collection over file.
	mkcol("/tree")
	put("/tree/child.txt", "tree-child")
	put("/tree-target", "old-file")
	resp = request(t, ts, "COPY", "/tree", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/tree-target"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("COPY folder over file status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if status, body := get("/tree-target/child.txt"); status != http.StatusOK || body != "tree-child" {
		t.Fatalf("GET copied child = %d %q", status, body)
	}

	// MOVE collection over collection.
	mkcol("/dir-src")
	put("/dir-src/a.txt", "a")
	mkcol("/dir-dst")
	put("/dir-dst/b.txt", "b")
	resp = request(t, ts, "MOVE", "/dir-src", "", primaryAccess, primarySecret, map[string]string{"Destination": ts.URL + "/dir-dst"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("MOVE folder over folder status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if status, body := get("/dir-dst/a.txt"); status != http.StatusOK || body != "a" {
		t.Fatalf("GET moved child = %d %q", status, body)
	}
	if status, _ := get("/dir-dst/b.txt"); status != http.StatusNotFound {
		t.Fatalf("GET overwritten dir child status = %d, want 404", status)
	}
	if status, _ := get("/dir-src/a.txt"); status != http.StatusNotFound {
		t.Fatalf("GET moved source child status = %d, want 404", status)
	}
}

func TestWebDAVCredentialRotationAndDeletion(t *testing.T) {
	ts, svc := newTestServer(t)

	_, cred, err := s3gw.CreateCredential(svc.DataDir, "mount", false)
	if err != nil {
		t.Fatal(err)
	}
	resp := request(t, ts, "MKCOL", "/docs", "", cred.AccessKey, cred.SecretKey, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("MKCOL with new credential status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	_, rotated, err := s3gw.RotateCredential(svc.DataDir, cred.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp = request(t, ts, http.MethodOptions, "/", "", cred.AccessKey, cred.SecretKey, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old credential status after rotation = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
	resp = request(t, ts, http.MethodOptions, "/", "", rotated.AccessKey, rotated.SecretKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotated credential status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	resp = request(t, ts, "PROPFIND", "/docs/", "", rotated.AccessKey, rotated.SecretKey, map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND with rotated credential status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	if _, err := s3gw.DeleteCredential(svc.DataDir, cred.ID); err != nil {
		t.Fatal(err)
	}
	resp = request(t, ts, http.MethodOptions, "/", "", rotated.AccessKey, rotated.SecretKey, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("deleted credential status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWebDAVLocksAreCredentialScoped(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, tc := range []struct{ access, secret string }{
		{primaryAccess, primarySecret},
		{writerAccess, writerSecret},
	} {
		resp := request(t, ts, http.MethodPut, "/shared.txt", "v1", tc.access, tc.secret, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("setup PUT status = %d", resp.StatusCode)
		}
		resp.Body.Close()
	}

	lockBody := `<?xml version="1.0" encoding="utf-8"?>
<D:lockinfo xmlns:D="DAV:">
  <D:lockscope><D:exclusive/></D:lockscope>
  <D:locktype><D:write/></D:locktype>
  <D:owner>scope</D:owner>
</D:lockinfo>`
	lock := func(access, secret string) string {
		t.Helper()
		resp := request(t, ts, "LOCK", "/shared.txt", lockBody, access, secret, map[string]string{"Content-Type": "application/xml", "Timeout": "Second-3600"})
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("LOCK status = %d, body=%s", resp.StatusCode, readBody(t, resp))
		}
		token := resp.Header.Get("Lock-Token")
		resp.Body.Close()
		if token == "" {
			t.Fatal("LOCK did not return a Lock-Token")
		}
		return token
	}
	unlock := func(access, secret, token string) {
		t.Helper()
		resp := request(t, ts, "UNLOCK", "/shared.txt", "", access, secret, map[string]string{"Lock-Token": token})
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("UNLOCK status = %d, body=%s", resp.StatusCode, readBody(t, resp))
		}
		resp.Body.Close()
	}

	primaryToken := lock(primaryAccess, primarySecret)
	// The writer's identically named path must not be blocked by the
	// primary credential's lock.
	resp := request(t, ts, http.MethodPut, "/shared.txt", "writer", writerAccess, writerSecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("writer PUT under primary lock status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	writerToken := lock(writerAccess, writerSecret)
	unlock(primaryAccess, primarySecret, primaryToken)
	resp = request(t, ts, http.MethodPut, "/shared.txt", "primary", primaryAccess, primarySecret, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("primary PUT under writer lock status = %d, body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	unlock(writerAccess, writerSecret, writerToken)
}

func TestAuthLimiterLocksAndResets(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	l := &authLimiter{attempts: map[string]*authAttemptState{}, now: func() time.Time { return now }}
	for i := 0; i < davAuthMaxFailures-1; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatalf("locked out after %d failures", i+1)
		}
	}
	if _, locked := l.locked("1.2.3.4"); locked {
		t.Fatal("locked before threshold")
	}
	if !l.recordFailure("1.2.3.4") {
		t.Fatal("threshold failure did not lock")
	}
	if _, locked := l.locked("1.2.3.4"); !locked {
		t.Fatal("not locked after threshold")
	}
	l.reset("1.2.3.4")
	if _, locked := l.locked("1.2.3.4"); locked {
		t.Fatal("still locked after reset")
	}
}

func TestAuthLimiterIgnoresFailuresDuringLockout(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	l := &authLimiter{attempts: map[string]*authAttemptState{}, now: func() time.Time { return now }}
	for i := 0; i < davAuthMaxFailures-1; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatalf("locked out after %d failures", i+1)
		}
	}
	if !l.recordFailure("1.2.3.4") {
		t.Fatal("threshold failure did not lock")
	}
	retry, locked := l.locked("1.2.3.4")
	if !locked || retry != davAuthLockout {
		t.Fatalf("lock = %v locked=%v, want %v", retry, locked, davAuthLockout)
	}
	for i := 0; i < davAuthMaxFailures*2; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatal("failure during lockout re-triggered lockout")
		}
	}
	if got, locked := l.locked("1.2.3.4"); !locked || got != retry {
		t.Fatalf("lockout changed during lockout: %v locked=%v, want %v", got, locked, retry)
	}

	now = now.Add(davAuthLockout)
	if _, locked := l.locked("1.2.3.4"); locked {
		t.Fatal("still locked after expiry")
	}
	for i := 0; i < davAuthMaxFailures-1; i++ {
		if l.recordFailure("1.2.3.4") {
			t.Fatalf("fresh window locked early after %d failures", i+1)
		}
	}
	if !l.recordFailure("1.2.3.4") {
		t.Fatal("fresh window did not lock at threshold")
	}
}

func TestAuthLimiterConcurrentFastPath(t *testing.T) {
	l := newAuthLimiter()
	// Successful requests from an IP with no recorded failures must be able
	// to use the lock-free reset/locked path without affecting later state.
	l.reset("192.0.2.1")
	if _, locked := l.locked("192.0.2.1"); locked {
		t.Fatal("fresh ip locked")
	}

	const workers = 8
	var triggered sync.WaitGroup
	for w := 0; w < workers; w++ {
		triggered.Add(1)
		go func(w int) {
			defer triggered.Done()
			ip := fmt.Sprintf("198.51.100.%d", w)
			lockouts := 0
			for i := 0; i < davAuthMaxFailures; i++ {
				_, _ = l.locked(ip)
				if l.recordFailure(ip) {
					lockouts++
				}
			}
			if lockouts != 1 {
				t.Errorf("%s lockouts = %d, want 1", ip, lockouts)
			}
			if _, locked := l.locked(ip); !locked {
				t.Errorf("%s not locked after threshold", ip)
			}
			l.reset(ip)
			if _, locked := l.locked(ip); locked {
				t.Errorf("%s still locked after reset", ip)
			}
		}(w)
	}
	triggered.Wait()

	for i := 0; i < davAuthMaxFailures-1; i++ {
		if l.recordFailure("203.0.113.9") {
			t.Fatalf("locked out after %d failures", i+1)
		}
	}
	if !l.recordFailure("203.0.113.9") {
		t.Fatal("threshold failure did not lock after concurrent resets")
	}
	if _, locked := l.locked("203.0.113.9"); !locked {
		t.Fatal("not locked after threshold")
	}
}
