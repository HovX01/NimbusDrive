package s3gw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

const (
	rootID     = "root"
	maxKeysCap = 1000
)

// Server is the S3-compatible front end over a NimbusDrive *app.Services.
type Server struct {
	svc       *app.Services
	cfg       Config
	loader    *CredentialLoader
	dataDir   string
	multipart *multipartTracker
	namespace *sync.RWMutex
	// authLimit throttles failed SigV4 authentication per client IP; see
	// auth_limit.go. Shared across the per-request Server clones below.
	authLimit *authLimiter
	// cred is the authenticated credential for the current request copy
	// (Handler clones the Server per request). A zero Credential means the
	// primary namespace, matching direct internal callers.
	cred   Credential
	upload *uploadBody
}

func New(svc *app.Services, cfg Config, dataDir string) *Server {
	t := newMultipartTracker(dataDir)
	go t.cleanStale()
	return &Server{
		svc:       svc,
		cfg:       cfg,
		loader:    NewCredentialLoader(dataDir, cfg.Enabled, cfg.Region),
		dataDir:   dataDir,
		multipart: t,
		namespace: &sync.RWMutex{},
		authLimit: newAuthLimiter(),
	}
}

// clientIP resolves the real client IP (honoring forwarding headers only
// from trusted proxies; see app.ResolveClientIP) for IP Guard evaluation
// and per-IP auth rate limiting.
func (s *Server) clientIP(r *http.Request) string {
	var trusted []netip.Prefix
	if s.svc != nil && s.svc.IPGuard != nil {
		trusted = s.svc.IPGuard.CurrentTrustedProxies()
	}
	return app.ResolveClientIP(r, trusted)
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, fmt.Sprintf("panic: %v", rec))
			}
		}()
		ip := s.clientIP(r)
		if s.svc != nil && s.svc.IPGuard != nil && s.svc.IPGuard.Enabled() {
			trusted := s.svc.IPGuard.CurrentTrustedProxies()
			check, err := s.svc.IPGuard.Evaluate(r.Context(), ip, app.RequestURL(r, app.PeerIsTrusted(r.RemoteAddr, trusted)), r.UserAgent())
			if err != nil {
				log.Printf("s3 ip guard: evaluate %s failed: %v", ip, err)
			}
			if !check.Allowed {
				writeS3Error(w, r, http.StatusForbidden, codeAccessDenied, fmt.Sprintf("ip %s is not allowed by the ip guard", ip))
				return
			}
		}
		if retryAfter, locked := s.authLimit.locked(ip); locked {
			secs := int(retryAfter.Seconds())
			if retryAfter%time.Second != 0 {
				secs++
			}
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			writeS3Error(w, r, http.StatusTooManyRequests, codeSlowDown, "too many failed authentication attempts; retry later")
			return
		}
		var cfg Config
		var err error
		if s.loader != nil {
			cfg, err = s.loader.Load()
		} else {
			cfg, err = Load(s.dataDir, s.cfg.Enabled, s.cfg.Region)
		}
		if err != nil {
			writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, "cannot load S3 credentials")
			return
		}
		defer func() {
			if r.Body != nil {
				r.Body.Close()
			}
		}()
		current := *s
		if r.Method == http.MethodPut {
			// Signature verification can spool the entire body and replace it with a file.
			current.upload = &uploadBody{ReadCloser: r.Body, started: time.Now()}
			if r.Body == http.NoBody || r.Body == nil {
				current.upload.received = current.upload.started
			} else {
				r.Body = current.upload
			}
		}
		cred, err := verifySigV4Credentials(r, cfg)
		if err != nil {
			code, reason, counted := authFailureReason(err)
			log.Printf("s3 auth failed ip=%s method=%s path=%s reason=%s",
				ip, r.Method, truncateForLog(r.URL.Path, 256), reason)
			if counted && s.authLimit.recordFailure(ip) {
				s.notifyAuthLockout(ip, reason, r)
			}
			writeS3Error(w, r, http.StatusForbidden, code, err.Error())
			return
		}
		s.authLimit.reset(ip)
		if cred.ReadOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
			log.Printf("s3 auth denied ip=%s method=%s path=%s reason=read-only credential",
				ip, r.Method, truncateForLog(r.URL.Path, 256))
			writeS3Error(w, r, http.StatusForbidden, codeAccessDenied, "credential is read-only")
			return
		}
		current.cfg = cfg
		current.cred = cred
		current.route(w, r)
	})
}

// route dispatches path-style requests: "/" is the service, "/bucket" is a
// bucket, "/bucket/key/with/slashes" is an object. r.URL.Path is already
// percent-decoded by net/http, so keys arrive decoded.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" {
		if r.Method == http.MethodGet {
			s.listBuckets(w, r)
			return
		}
		writeS3Error(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		return
	}
	bucket, rest := splitFirst(p)
	allowed := ""
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			allowed = "list-type prefix delimiter max-keys marker continuation-token start-after encoding-type fetch-owner location uploads key-marker upload-id-marker max-uploads"
		case http.MethodPost:
			allowed = "delete"
		}
	} else {
		switch r.Method {
		case http.MethodGet:
			allowed = "uploadId part-number-marker max-parts response-content-type response-content-disposition response-content-language response-content-encoding response-cache-control response-expires"
		case http.MethodPut:
			allowed = "uploadId partNumber"
		case http.MethodPost:
			allowed = "uploads uploadId"
		case http.MethodDelete:
			allowed = "uploadId"
		}
	}
	for query := range r.URL.Query() {
		if query != "x-id" && !strings.HasPrefix(query, "X-Amz-") && !slices.Contains(strings.Fields(allowed), query) {
			writeS3Error(w, r, http.StatusNotImplemented, "NotImplemented", "S3 query operation not supported: "+query)
			return
		}
	}
	// Bucket removal must exclude writes between its emptiness check and deletion.
	if rest == "" && r.Method == http.MethodDelete {
		s.namespace.Lock()
		defer s.namespace.Unlock()
	} else {
		s.namespace.RLock()
		defer s.namespace.RUnlock()
	}
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			s.listObjects(w, r, bucket)
		case http.MethodHead:
			s.headBucket(w, r, bucket)
		case http.MethodPut:
			s.createBucket(w, r, bucket)
		case http.MethodPost:
			if _, ok := r.URL.Query()["delete"]; ok {
				s.deleteObjects(w, r, bucket)
				return
			}
			writeS3Error(w, r, http.StatusBadRequest, codeInvalidRequest, "unsupported POST")
		case http.MethodDelete:
			s.deleteBucket(w, r, bucket)
		default:
			writeS3Error(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
		}
		return
	}
	if _, err := bucketNodeIn(r.Context(), s.svc, s.cred, bucket); err != nil {
		writeS3Error(w, r, errorStatus(err), codeNoSuchBucket, err.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.getObject(w, r, bucket, rest)
	case http.MethodHead:
		s.headObject(w, r, bucket, rest)
	case http.MethodPut:
		s.putObject(w, r, bucket, rest)
	case http.MethodPost:
		s.postObject(w, r, bucket, rest)
	case http.MethodDelete:
		s.deleteObject(w, r, bucket, rest)
	default:
		writeS3Error(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (s *Server) listBuckets(w http.ResponseWriter, r *http.Request) {
	// Only the authenticated credential's own buckets are listed; another
	// credential may own a bucket with the same name in its namespace.
	buckets, err := ListBucketsFor(r.Context(), s.svc, s.cred)
	if err != nil {
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}
	var out listAllMyBucketsResult
	out.Owner = s3Owner{ID: "nimbus", DisplayName: "nimbus"}
	for _, b := range buckets {
		out.Buckets.Bucket = append(out.Buckets.Bucket, s3BucketInfo{Name: b.Name, CreationDate: iso8601(b.CreatedAt)})
	}
	if out.Buckets.Bucket == nil {
		out.Buckets.Bucket = []s3BucketInfo{}
	}
	writeXML(w, http.StatusOK, out)
}

func (s *Server) headBucket(w http.ResponseWriter, r *http.Request, bucket string) {
	if _, err := bucketNodeIn(r.Context(), s.svc, s.cred, bucket); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeS3Error(w, r, http.StatusNotFound, codeNoSuchBucket, "bucket does not exist")
			return
		}
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}
	w.Header().Set("X-Amz-Bucket-Region", s.cfg.Region)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) createBucket(w http.ResponseWriter, r *http.Request, bucket string) {
	if err := ValidateBucketName(bucket); err != nil {
		writeS3Error(w, r, http.StatusBadRequest, codeInvalidBucketName, err.Error())
		return
	}
	parentID, err := namespaceParentID(r.Context(), s.svc, s.cred, true)
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	if _, err := s.svc.Nodes.FindChildByName(r.Context(), parentID, bucket); err == nil {
		writeS3Error(w, r, http.StatusConflict, codeBucketAlreadyOwned, "bucket already exists")
		return
	} else if !errors.Is(err, domain.ErrNotFound) {
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}
	if _, err := s.svc.MkdirInFolder(r.Context(), parentID, bucket); err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	w.Header().Set("Location", "/"+bucket)
	w.Header().Set("X-Amz-Bucket-Region", s.cfg.Region)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	ctx := r.Context()
	q := r.URL.Query()
	bNode, err := bucketNodeIn(ctx, s.svc, s.cred, bucket)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeS3Error(w, r, http.StatusNotFound, codeNoSuchBucket, "bucket does not exist")
			return
		}
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}
	if _, ok := q["uploads"]; ok {
		s.listMultipartUploads(w, r, bucket)
		return
	}
	if _, ok := q["location"]; ok {
		writeXML(w, http.StatusOK, locationConstraintResult{Region: s.cfg.Region})
		return
	}

	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	maxKeys := clampInt(intQueryDefault(q.Get("max-keys"), maxKeysCap), 0, maxKeysCap)
	marker := q.Get("marker")
	if q.Get("list-type") == "2" {
		marker = q.Get("start-after")
	}
	if token := q.Get("continuation-token"); token != "" {
		marker = token
	}
	encodeURL := strings.EqualFold(q.Get("encoding-type"), "url")
	enc := func(v string) string {
		if encodeURL {
			return uriEncode(v)
		}
		return v
	}

	result := listBucketResult{
		Name:         bucket,
		Prefix:       enc(prefix),
		Delimiter:    enc(delimiter),
		MaxKeys:      maxKeys,
		EncodingType: q.Get("encoding-type"),
		Contents:     []s3Object{},
	}
	if q.Get("list-type") == "2" {
		result.ContinuationToken = q.Get("continuation-token")
		result.StartAfter = enc(q.Get("start-after"))
	} else {
		result.Marker = enc(q.Get("marker"))
	}

	// Resolve the folder the prefix points at. folderKey is the deepest folder
	// implied by the prefix; literal is the remaining name filter (used only
	// when the prefix does not end with the delimiter).
	folderKey, _ := splitPrefix(prefix)
	listNode, err := s.resolveFolder(ctx, bNode.ID, folderKey)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeXML(w, http.StatusOK, result) // prefix matches nothing
			return
		}
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}

	type entry struct {
		key    string
		node   domain.Node
		common bool
	}
	var entries []entry
	prefixes := map[string]bool{}
	if err := walkTree(ctx, s.svc, listNode.ID, folderKey, func(key string, n domain.Node) {
		if !strings.HasPrefix(key, prefix) {
			return
		}
		isCommon := false
		if delimiter != "" {
			if i := strings.Index(strings.TrimPrefix(key, prefix), delimiter); i >= 0 {
				key = key[:len(prefix)+i+len(delimiter)]
				if prefixes[key] {
					return
				}
				prefixes[key] = true
				isCommon = true
			}
		}
		if key > marker {
			entries = append(entries, entry{key: key, node: n, common: isCommon})
		}
	}); err != nil {
		writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
	if maxKeys > 0 && len(entries) > maxKeys {
		result.IsTruncated = true
		entries = entries[:maxKeys]
		lastKey := entries[len(entries)-1].key
		if q.Get("list-type") == "2" {
			result.NextContinuationToken = lastKey
		} else {
			result.NextMarker = enc(lastKey)
		}
	} else if maxKeys == 0 {
		entries = nil
	}
	for _, e := range entries {
		if e.common {
			result.CommonPrefixes = append(result.CommonPrefixes, s3CommonPrefix{Prefix: enc(e.key)})
		} else {
			object := s3Object{
				Key: enc(e.key), LastModified: iso8601(e.node.UpdatedAt), ETag: etag(e.node),
				Size: e.node.Size, StorageClass: "STANDARD",
			}
			if q.Get("list-type") != "2" || q.Get("fetch-owner") == "true" {
				object.Owner = &s3Owner{ID: "nimbus", DisplayName: "nimbus"}
			}
			result.Contents = append(result.Contents, object)
		}
	}
	result.KeyCount = len(entries)
	writeXML(w, http.StatusOK, result)
}

func (s *Server) getObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	if uploadID := r.URL.Query().Get("uploadId"); uploadID != "" {
		s.listParts(w, r, bucket, key, uploadID)
		return
	}
	node, err := s.lookupObject(r.Context(), bucket, key)
	if err != nil {
		writeObjectError(w, r, err)
		return
	}
	if node.Type != domain.NodeFile || node.Status != domain.StatusReady {
		writeS3Error(w, r, http.StatusNotFound, codeNoSuchKey, "key does not exist")
		return
	}
	contentType := node.MimeType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", etag(node))
	w.Header().Set("Last-Modified", node.UpdatedAt.UTC().Format(http.TimeFormat))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Amz-Storage-Class", "STANDARD")
	for _, header := range []string{"Content-Type", "Content-Disposition", "Content-Language", "Content-Encoding", "Cache-Control", "Expires"} {
		if value := r.URL.Query().Get("response-" + strings.ToLower(header)); value != "" {
			w.Header().Set(header, value)
		}
	}

	start, end, ok, err := parseObjectRange(r.Header.Get("Range"), node.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", node.Size))
		writeS3Error(w, r, http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "invalid range")
		return
	}
	if !ok {
		w.Header().Set("Content-Length", strconv.FormatInt(node.Size, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = s.svc.Download(r.Context(), node.ID, w)
		}
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, node.Size))
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method == http.MethodGet {
		_, _ = s.svc.DownloadRange(r.Context(), node.ID, w, start, end)
	}
}

func (s *Server) headObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	s.getObject(w, r, bucket, key)
}

type uploadBody struct {
	io.ReadCloser
	started  time.Time
	received time.Time
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	// A separate EOF read can happen after Telegram finishes the last full chunk.
	if n > 0 || (err == io.EOF && b.received.IsZero()) {
		b.received = time.Now()
	}
	return n, err
}

func (s *Server) putObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()
	if q.Has("uploadId") || q.Has("partNumber") {
		if q.Get("uploadId") == "" || q.Get("partNumber") == "" {
			writeS3Error(w, r, http.StatusBadRequest, codeInvalidRequest, "uploadId and partNumber are required together")
			return
		}
		s.uploadPart(w, r, bucket, key, q.Get("uploadId"), q.Get("partNumber"))
		return
	}
	if r.Header.Get("X-Amz-Copy-Source") != "" {
		s.copyObject(w, r, bucket, key)
		return
	}
	if key == "" {
		writeS3Error(w, r, http.StatusBadRequest, codeInvalidRequest, "object key required")
		return
	}
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	node, err := s.storeObject(r.Context(), bucket, key, contentType, chunkedBody(r))
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	app.LogGatewayUpload("s3", node, s.upload.started, s.upload.received)
	w.Header().Set("ETag", etag(node))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) postObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()
	if _, ok := q["uploads"]; ok {
		if _, err := bucketNodeIn(r.Context(), s.svc, s.cred, bucket); err != nil {
			writeS3Error(w, r, http.StatusNotFound, codeNoSuchBucket, "bucket does not exist")
			return
		}
		if err := validateObjectKey(key); err != nil {
			writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
			return
		}
		uploadID, err := s.multipart.create(s.cred.namespaceKey(), bucket, key, r.Header.Get("Content-Type"))
		if err != nil {
			writeS3Error(w, r, http.StatusInternalServerError, codeInternalError, err.Error())
			return
		}
		writeXML(w, http.StatusOK, initiateMultipartResult{Bucket: bucket, Key: key, UploadID: uploadID})
		return
	}
	if uploadID := q.Get("uploadId"); uploadID != "" {
		s.completeMultipart(w, r, bucket, key, uploadID)
		return
	}
	writeS3Error(w, r, http.StatusBadRequest, codeInvalidRequest, "unsupported POST")
}

func (s *Server) deleteObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()
	if uploadID := q.Get("uploadId"); uploadID != "" {
		if _, err := s.multipart.getForObject(uploadID, s.cred.namespaceKey(), bucket, key); err != nil {
			writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
			return
		}
		if err := s.multipart.abort(uploadID); err != nil {
			writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.deleteKey(r.Context(), bucket, key); err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) uploadPart(w http.ResponseWriter, r *http.Request, bucket, key, uploadID, partNoRaw string) {
	if _, err := s.multipart.getForObject(uploadID, s.cred.namespaceKey(), bucket, key); err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	partNo, err := strconv.Atoi(strings.TrimSpace(partNoRaw))
	if err != nil || partNo < 1 || partNo > 10000 {
		writeS3Error(w, r, http.StatusBadRequest, codeInvalidPart, "part number must be 1..10000")
		return
	}
	md5Hex, err := s.multipart.putPart(uploadID, partNo, chunkedBody(r), decodedBodySize(r))
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	w.Header().Set("ETag", `"`+md5Hex+`"`)
	w.WriteHeader(http.StatusOK)
}

// s3CompleteTimeout bounds a detached CompleteMultipartUpload Telegram
// upload after the client/proxy has disconnected.
const s3CompleteTimeout = time.Hour

func (s *Server) completeMultipart(w http.ResponseWriter, r *http.Request, bucket, key, uploadID string) {
	up, err := s.multipart.getForObject(uploadID, s.cred.namespaceKey(), bucket, key)
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	var req completeMultipartRequest
	if err := decodeXMLBody(r, &req); err != nil {
		writeS3Error(w, r, http.StatusBadRequest, codeMalformedXML, err.Error())
		return
	}
	reader, finish, err := s.multipart.assemble(uploadID, req.Parts)
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	completed := false
	defer func() { finish(completed) }()
	// Prefer the content type from the initiate request; the complete request's
	// own Content-Type describes its XML body, not the object.
	contentType := "application/octet-stream"
	if up.ContentType != "" {
		contentType = up.ContentType
	}
	// reader streams staged part files from local disk (not r.Body), so keep
	// the Telegram upload and DB publish running even if the S3 client or a
	// reverse proxy times out CompleteMultipartUpload and disconnects.
	// Otherwise cancellation aborts the upload and rollbackUpload deletes
	// already-uploaded Telegram parts, forcing every retry to start from zero.
	// A concurrent client retry sees 409 OperationAborted until this finishes.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), s3CompleteTimeout)
	defer cancel()
	node, err := s.storeObject(ctx, bucket, key, contentType, reader)
	if err != nil {
		writeS3Error(w, r, errorStatus(err), errorCode(err), err.Error())
		return
	}
	completed = true
	app.LogGatewayUpload("s3-multipart", node, up.Initiated, reader.received)
	writeXML(w, http.StatusOK, completeMultipartResult{
		Location: "/" + bucket + "/" + key,
		Bucket:   bucket,
		Key:      key,
		ETag:     etag(node),
	})
}

// storeObject creates or replaces the object at key, streaming bytes straight
// into the drive's chunked storage backend.
func (s *Server) storeObject(ctx context.Context, bucket, key, contentType string, reader io.Reader) (domain.Node, error) {
	if err := validateObjectKey(key); err != nil {
		return domain.Node{}, err
	}
	folderPath, name := splitKey(key)
	bNode, err := bucketNodeIn(ctx, s.svc, s.cred, bucket)
	if err != nil {
		return domain.Node{}, err
	}
	folder, err := s.ensureFolderPath(ctx, bNode.ID, folderPath)
	if err != nil {
		return domain.Node{}, err
	}
	if existing, err := s.svc.Nodes.FindChildByName(ctx, folder.ID, name); err == nil {
		if existing.Type != domain.NodeFile {
			return domain.Node{}, domain.ErrConflict
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Node{}, err
	}
	// Stage under a unique name so concurrent PUTs cannot expose partial objects.
	node, err := s.svc.StageObjectInFolder(ctx, folder.ID, uuid.NewString(), contentType, reader)
	if err != nil {
		return domain.Node{}, err
	}
	if err := s.svc.Nodes.Replace(ctx, node.ID, name); err != nil {
		_ = s.svc.Delete(ctx, node.ID)
		return domain.Node{}, err
	}
	// Replace publishes the staged row under name and marks it ready; avoid
	// re-reading metadata the caller only needs for the ETag.
	node.Name = name
	node.Status = domain.StatusReady
	node.UpdatedAt = time.Now().UTC()
	return node, nil
}

// shortcut: keys follow drive path/name rules; use a separate key index for flat S3 namespaces.
func validateObjectKey(key string) error {
	if key == "" || len(key) > 1024 || !utf8.ValidString(key) {
		return fmt.Errorf("%w: object key must be 1..1024 UTF-8 bytes", domain.ErrValidation)
	}
	segments := strings.Split(key, "/")
	for i, segment := range segments {
		if segment == "" && i == len(segments)-1 {
			continue
		}
		if err := domain.ValidateNodeName(segment); err != nil {
			return err
		}
	}
	return nil
}
