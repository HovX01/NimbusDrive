package webdavgw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
	xwebdav "golang.org/x/net/webdav"
)

const (
	rootNodeID       = "root"
	virtualRootID    = "webdav-root:"
	containerPrefix  = ".s3-"
	webdavTempSubdir = "webdav-tmp"
)

type driveFS struct {
	svc     *app.Services
	tempDir string
}

func newDriveFS(svc *app.Services, dataDir string) (*driveFS, error) {
	tempDir := filepath.Join(dataDir, webdavTempSubdir)
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, fmt.Errorf("webdav temp dir: %w", err)
	}
	return &driveFS{svc: svc, tempDir: tempDir}, nil
}

// Stat implements webdav.FileSystem.
func (fs *driveFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	node, err := fs.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	return fs.infoFor(node), nil
}

// Mkdir implements webdav.FileSystem.
func (fs *driveFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	cred, err := fs.credential(ctx)
	if err != nil {
		return err
	}
	parts, err := splitPath(name)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return os.ErrExist
	}
	if isPrimary(cred) && reservedName(parts[0]) {
		return os.ErrPermission
	}

	parentID, err := fs.parentIDForNew(ctx, cred, parts)
	if err != nil {
		return err
	}
	target := parts[len(parts)-1]
	exists, err := fs.pathExists(ctx, cred, parts)
	if err != nil {
		return err
	}
	if exists {
		return os.ErrExist
	}
	created, err := fs.svc.MkdirInFolder(ctx, parentID, target)
	if err != nil {
		return mapFSError(err)
	}
	cache := requestCacheFrom(ctx)
	cache.putNode(canonicalPath(parts), created)
	cache.deleteList(parentID)
	return nil
}

// OpenFile implements webdav.FileSystem.
func (fs *driveFS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (xwebdav.File, error) {
	// PUT and COPY use O_WRONLY/O_TRUNC (or O_RDWR|O_CREATE|O_TRUNC). A bare
	// O_RDWR is used by PROPPATCH to inspect dead properties and must not
	// create or truncate anything.
	if flag&(os.O_WRONLY|os.O_TRUNC) != 0 || (flag&os.O_CREATE != 0 && flag&os.O_RDWR != 0) {
		if flag&os.O_APPEND != 0 {
			return nil, os.ErrInvalid
		}
		return fs.openWrite(ctx, name)
	}
	cred, err := fs.credential(ctx)
	if err != nil {
		return nil, err
	}
	parts, err := splitPath(name)
	if err != nil {
		return nil, err
	}
	node, err := fs.resolveParts(ctx, cred, parts)
	if err != nil {
		return nil, err
	}
	return fs.newReadFile(ctx, node, cred, canonicalPath(parts)), nil
}

// RemoveAll implements webdav.FileSystem. DELETE in WebDAV removes a resource
// recursively; Nimbus moves it to drive trash so it stays recoverable.
func (fs *driveFS) RemoveAll(ctx context.Context, name string) error {
	parts, err := splitPath(name)
	if err != nil {
		return err
	}
	if len(parts) == 0 {
		return os.ErrPermission
	}
	node, err := fs.resolve(ctx, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := fs.svc.Delete(ctx, node.ID); err != nil {
		return mapFSError(err)
	}
	cache := requestCacheFrom(ctx)
	var parentID string
	if node.ParentID != nil {
		parentID = *node.ParentID
	}
	p := canonicalPath(parts)
	if node.Type == domain.NodeFolder {
		cache.invalidateTree(p, parentID)
	} else {
		cache.invalidateNode(p, parentID)
	}
	return nil
}

// Rename implements webdav.FileSystem. The library removes an existing
// destination before calling Rename when Overwrite: T is in effect.
func (fs *driveFS) Rename(ctx context.Context, oldName, newName string) error {
	cred, err := fs.credential(ctx)
	if err != nil {
		return err
	}
	oldParts, err := splitPath(oldName)
	if err != nil {
		return err
	}
	newParts, err := splitPath(newName)
	if err != nil {
		return err
	}
	if len(oldParts) == 0 || len(newParts) == 0 {
		return os.ErrPermission
	}
	if isPrimary(cred) && reservedName(newParts[0]) {
		return os.ErrPermission
	}
	node, err := fs.resolve(ctx, oldName)
	if err != nil {
		return err
	}
	if node.ID == rootNodeID {
		return os.ErrPermission
	}
	parentID, err := fs.parentIDForExisting(ctx, cred, newParts)
	if err != nil {
		return err
	}
	target := newParts[len(newParts)-1]
	oldParentID := rootNodeID
	if node.ParentID != nil && *node.ParentID != "" {
		oldParentID = *node.ParentID
	}
	cache := requestCacheFrom(ctx)
	oldKey, newKey := canonicalPath(oldParts), canonicalPath(newParts)
	invalidate := func() {
		if node.Type == domain.NodeFolder {
			cache.invalidateTree(oldKey, oldParentID, parentID)
			cache.invalidateTree(newKey, oldParentID, parentID)
		} else {
			cache.invalidateNode(oldKey, oldParentID, parentID)
			cache.invalidateNode(newKey, oldParentID, parentID)
		}
	}
	if oldParentID == parentID {
		if node.Name == target {
			return nil
		}
		exists, err := fs.pathExists(ctx, cred, newParts)
		if err != nil {
			return err
		}
		if exists {
			return os.ErrExist
		}
		_, err = fs.svc.Rename(ctx, node.ID, target)
		if err != nil {
			return mapFSError(err)
		}
		invalidate()
		return nil
	}

	exists, err := fs.pathExists(ctx, cred, newParts)
	if err != nil {
		return err
	}
	if exists {
		return os.ErrExist
	}
	if _, err := fs.svc.Move(ctx, node.ID, parentID); err != nil {
		return mapFSError(err)
	}
	if node.Name == target {
		invalidate()
		return nil
	}
	if _, err := fs.svc.Rename(ctx, node.ID, target); err != nil {
		// Best effort rollback so a failed cross-folder rename does not
		// leave the node in the destination folder under its old name.
		_, _ = fs.svc.Move(ctx, node.ID, oldParentID)
		return mapFSError(err)
	}
	invalidate()
	return nil
}
func (fs *driveFS) openWrite(ctx context.Context, name string) (xwebdav.File, error) {
	cred, err := fs.credential(ctx)
	if err != nil {
		return nil, err
	}
	parts, err := splitPath(name)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, os.ErrPermission
	}
	if isPrimary(cred) && reservedName(parts[0]) {
		return nil, os.ErrPermission
	}

	parentID, err := fs.parentIDForNew(ctx, cred, parts)
	if err != nil {
		return nil, err
	}
	target := parts[len(parts)-1]
	existing, err := fs.resolveParts(ctx, cred, parts)
	if err == nil {
		if existing.Type == domain.NodeFolder {
			return nil, os.ErrExist
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	canonical := canonicalPath(parts)
	hint, hasHint := writeHintsFromContext(ctx)[canonical]

	// Reserve disk for the PUT body before staging it, exactly like the
	// main upload and multipart paths. Unknown length reserves all
	// currently available space; the write limit then enforces it.
	var writeLimit int64
	var release func()
	if hasHint && hint.hasSize {
		writeLimit, release, err = app.ReserveUpload(fs.tempDir, hint.size)
	} else {
		writeLimit, release, err = app.ReserveUpload(fs.tempDir, -1)
	}
	if err != nil {
		return nil, err
	}

	temp, err := os.CreateTemp(fs.tempDir, "upload-*")
	if err != nil {
		release()
		return nil, err
	}
	contentType := ""
	if hasHint {
		contentType = hint.contentType
	}
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(target))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	f := &davWriteFile{
		fs:          fs,
		ctx:         ctx,
		path:        canonical,
		parentID:    parentID,
		name:        target,
		contentType: contentType,
		temp:        temp,
		body:        bodyStateFromContext(ctx),
		started:     time.Now(),
		writeLimit:  writeLimit,
		release:     release,
	}
	if hasHint && hint.hasSize {
		f.expectedSize = hint.size
		f.hasExpectedSize = true
	}
	return f, nil
}

// parentIDForNew resolves the parent for a new top-level name, creating the
// per-credential namespace container when needed.
func (fs *driveFS) parentIDForNew(ctx context.Context, cred s3gw.Credential, parts []string) (string, error) {
	if len(parts) == 1 {
		return fs.namespaceID(ctx, cred, true)
	}
	parent, err := fs.resolveParts(ctx, cred, parts[:len(parts)-1])
	if err != nil {
		return "", err
	}
	if parent.Type != domain.NodeFolder {
		return "", os.ErrNotExist
	}
	return parent.ID, nil
}

func (fs *driveFS) parentIDForExisting(ctx context.Context, cred s3gw.Credential, parts []string) (string, error) {
	if len(parts) == 1 {
		return fs.namespaceID(ctx, cred, false)
	}
	parent, err := fs.resolveParts(ctx, cred, parts[:len(parts)-1])
	if err != nil {
		return "", err
	}
	if parent.Type != domain.NodeFolder {
		return "", os.ErrNotExist
	}
	return parent.ID, nil
}

func (fs *driveFS) resolve(ctx context.Context, name string) (domain.Node, error) {
	cred, err := fs.credential(ctx)
	if err != nil {
		return domain.Node{}, err
	}
	parts, err := splitPath(name)
	if err != nil {
		return domain.Node{}, err
	}
	return fs.resolveParts(ctx, cred, parts)
}

// resolveParts resolves a path that has already been split and validated, so
// callers that parse a path anyway (OpenFile, parent lookups) only pay once.
func (fs *driveFS) resolveParts(ctx context.Context, cred s3gw.Credential, parts []string) (domain.Node, error) {
	cache := requestCacheFrom(ctx)
	key := canonicalPath(parts)
	if node, ok := cache.getNode(key); ok {
		return node, nil
	}
	if cache.hasMiss(key) {
		return domain.Node{}, os.ErrNotExist
	}
	if len(parts) == 0 {
		node, err := fs.rootNode(ctx, cred)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cache.putMiss(key)
			}
			return domain.Node{}, err
		}
		cache.putNode(key, node)
		return node, nil
	}
	if isPrimary(cred) && reservedName(parts[0]) {
		cache.putMiss(key)
		return domain.Node{}, os.ErrNotExist
	}
	var node domain.Node
	if isPrimary(cred) {
		node = domain.Node{ID: rootNodeID, Type: domain.NodeFolder}
	} else {
		var err error
		node, err = fs.namespaceNode(ctx, cred, false)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				cache.putMiss(key)
			}
			return domain.Node{}, err
		}
	}
	// key is "/part0/part1/...", so each prefix is a slice of key; avoid
	// re-joining parts for every path component.
	childEnd := 1
	for i, part := range parts {
		if i > 0 {
			childEnd++
		}
		childEnd += len(part)
		childKey := key[:childEnd]
		if child, ok := cache.getNode(childKey); ok {
			if i < len(parts)-1 && child.Type != domain.NodeFolder {
				cache.putMiss(key)
				return domain.Node{}, os.ErrNotExist
			}
			node = child
			continue
		}
		if cache.hasMiss(childKey) {
			return domain.Node{}, os.ErrNotExist
		}
		if i > 0 && node.Type != domain.NodeFolder {
			cache.putMiss(key)
			return domain.Node{}, os.ErrNotExist
		}
		child, err := fs.svc.Nodes.FindChildByName(ctx, node.ID, part)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				cache.putMiss(childKey)
				return domain.Node{}, os.ErrNotExist
			}
			return domain.Node{}, err
		}
		cache.putNode(childKey, child)
		if i < len(parts)-1 && child.Type != domain.NodeFolder {
			cache.putMiss(key)
			return domain.Node{}, os.ErrNotExist
		}
		node = child
	}
	return node, nil
}

func (fs *driveFS) pathExists(ctx context.Context, cred s3gw.Credential, parts []string) (bool, error) {
	_, err := fs.resolveParts(ctx, cred, parts)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (fs *driveFS) rootNode(ctx context.Context, cred s3gw.Credential) (domain.Node, error) {
	cache := requestCacheFrom(ctx)
	if node, ok := cache.getNode("/"); ok {
		return node, nil
	}
	if isPrimary(cred) {
		node, err := fs.svc.Nodes.Get(ctx, rootNodeID)
		if err != nil {
			return domain.Node{}, mapFSError(err)
		}
		cache.putNode("/", node)
		return node, nil
	}
	node, err := fs.namespaceNode(ctx, cred, false)
	if errors.Is(err, os.ErrNotExist) {
		node = virtualRoot(cred)
		cache.putNode("/", node)
		return node, nil
	}
	if err != nil {
		return domain.Node{}, err
	}
	cache.putNode("/", node)
	return node, nil
}

// namespaceNode returns the root node of cred's namespace. Primary
// credentials use the drive root; additional credentials use ".s3-<id>",
// created lazily for writes.
func (fs *driveFS) namespaceNode(ctx context.Context, cred s3gw.Credential, create bool) (domain.Node, error) {
	if isPrimary(cred) {
		node, err := fs.svc.Nodes.Get(ctx, rootNodeID)
		return node, mapFSError(err)
	}
	cache := requestCacheFrom(ctx)
	if node, ok := cache.getNamespace(cred.ID); ok {
		return node, nil
	}
	container := containerPrefix + cred.ID
	node, err := fs.svc.Nodes.FindChildByName(ctx, rootNodeID, container)
	switch {
	case err == nil:
		if node.Type != domain.NodeFolder {
			return domain.Node{}, domain.ErrConflict
		}
		cache.putNamespace(cred.ID, node)
		return node, nil
	case errors.Is(err, domain.ErrNotFound) && !create:
		return domain.Node{}, os.ErrNotExist
	case errors.Is(err, domain.ErrNotFound):
		child, err := fs.svc.MkdirInFolder(ctx, rootNodeID, container)
		if errors.Is(err, domain.ErrConflict) {
			child, err = fs.svc.Nodes.FindChildByName(ctx, rootNodeID, container)
		}
		if err != nil {
			return domain.Node{}, mapFSError(err)
		}
		if child.Type != domain.NodeFolder {
			return domain.Node{}, domain.ErrConflict
		}
		cache.putNamespace(cred.ID, child)
		cache.deleteList(rootNodeID)
		return child, nil
	default:
		return domain.Node{}, err
	}
}

// namespaceID returns the root ID of cred's namespace.
func (fs *driveFS) namespaceID(ctx context.Context, cred s3gw.Credential, create bool) (string, error) {
	if isPrimary(cred) {
		return rootNodeID, nil
	}
	node, err := fs.namespaceNode(ctx, cred, create)
	if err != nil {
		return "", err
	}
	return node.ID, nil
}
func (fs *driveFS) listChildrenAt(ctx context.Context, node domain.Node, cred s3gw.Credential, dirPath string) ([]domain.Node, error) {
	cache := requestCacheFrom(ctx)
	if strings.HasPrefix(node.ID, virtualRootID) {
		cache.putList(node.ID, nil)
		return nil, nil
	}
	if nodes, ok := cache.getList(node.ID); ok {
		return nodes, nil
	}
	nodes, err := fs.svc.Nodes.ListChildren(ctx, node.ID)
	if err != nil {
		return nil, mapFSError(err)
	}
	if isPrimary(cred) && node.ID == rootNodeID {
		filtered := nodes[:0]
		for _, n := range nodes {
			if !reservedName(n.Name) {
				filtered = append(filtered, n)
			}
		}
		nodes = filtered
	}
	cache.putList(node.ID, nodes)
	cache.putChildren(dirPath, nodes)
	return nodes, nil
}

func (fs *driveFS) infoFor(node domain.Node) *davInfo {
	return &davInfo{node: node, name: node.Name}
}

func (fs *driveFS) childInfos(ctx context.Context, node domain.Node, cred s3gw.Credential, dirPath string) ([]os.FileInfo, error) {
	nodes, err := fs.listChildrenAt(ctx, node, cred, dirPath)
	if err != nil {
		return nil, err
	}
	out := make([]os.FileInfo, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, fs.infoFor(n))
	}
	return out, nil
}

func (fs *driveFS) credential(ctx context.Context) (s3gw.Credential, error) {
	cred, ok := credentialFromContext(ctx)
	if !ok {
		return s3gw.Credential{}, os.ErrPermission
	}
	return cred, nil
}

// copyHints maps every file destination of a COPY to its source size and
// content type. A truncated source read can then be detected before the
// destination is published.
func (fs *driveFS) copyHints(ctx context.Context, src, destination, depth string) (writeHints, bool) {
	u, err := url.Parse(destination)
	if err != nil || u.Path == "" {
		return nil, false
	}
	srcNode, err := fs.resolve(ctx, src)
	if err != nil {
		return nil, false
	}
	dstRoot := pathKey(u.Path)
	hints := writeHints{}
	if srcNode.Type == domain.NodeFile {
		hints[dstRoot] = writeHint{size: srcNode.Size, hasSize: true, contentType: srcNode.MimeType}
		return hints, true
	}
	if depth == "0" {
		return hints, true
	}
	cred, err := fs.credential(ctx)
	if err != nil {
		return nil, false
	}
	srcRoot := pathKey(src)
	var walk func(domain.Node, string, string) bool
	walk = func(parent domain.Node, srcPath, dstPath string) bool {
		children, err := fs.listChildrenAt(ctx, parent, cred, srcPath)
		if err != nil {
			return false
		}
		for _, child := range children {
			childSrc := path.Join(srcPath, child.Name)
			childDst := path.Join(dstPath, child.Name)
			if child.Type == domain.NodeFolder {
				if !walk(child, childSrc, childDst) {
					return false
				}
				continue
			}
			hints[childDst] = writeHint{size: child.Size, hasSize: true, contentType: child.MimeType}
		}
		return true
	}
	if !walk(srcNode, srcRoot, dstRoot) {
		return nil, false
	}
	return hints, true
}
func virtualRoot(cred s3gw.Credential) domain.Node {
	return domain.Node{
		ID:        virtualRootID + cred.ID,
		Name:      "",
		Type:      domain.NodeFolder,
		MimeType:  "inode/directory",
		Status:    domain.StatusReady,
		CreatedAt: time.Unix(0, 0).UTC(),
		UpdatedAt: time.Unix(0, 0).UTC(),
	}
}

func isPrimary(cred s3gw.Credential) bool {
	return cred.Primary || cred.ID == "" || cred.ID == s3gw.PrimaryCredentialID
}

func reservedName(name string) bool {
	return strings.HasPrefix(name, containerPrefix)
}

func splitPath(name string) ([]string, error) {
	if name == "" || name == "/" {
		return nil, nil
	}
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	name = strings.TrimSuffix(name, "/")
	if name == "" || name == "/" {
		return nil, nil
	}
	if strings.Contains(name, `\`) || !utf8.ValidString(name) {
		return nil, os.ErrInvalid
	}
	parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, os.ErrInvalid
		}
		if err := domain.ValidateNodeName(part); err != nil {
			return nil, os.ErrInvalid
		}
	}
	return parts, nil
}

func pathKey(name string) string {
	parts, err := splitPath(name)
	if err != nil || len(parts) == 0 {
		return "/"
	}
	return "/" + strings.Join(parts, "/")
}

func mapFSError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrNotFound):
		return os.ErrNotExist
	case errors.Is(err, domain.ErrConflict):
		return os.ErrExist
	case errors.Is(err, domain.ErrValidation):
		return os.ErrInvalid
	default:
		return err
	}
}

// davInfo is the os.FileInfo implementation returned by the virtual file
// system. The optional ETag and ContentType interfaces let WebDAV clients see
// stable metadata without opening file contents.
type davInfo struct {
	node domain.Node
	name string
	file *davWriteFile
}

func (i *davInfo) Name() string {
	if i.file != nil {
		return i.file.name
	}
	return i.name
}

func (i *davInfo) Size() int64 {
	if i.file != nil {
		if i.file.node.ID != "" {
			return i.file.node.Size
		}
		return i.file.written
	}
	return i.node.Size
}

func (i *davInfo) Mode() os.FileMode {
	if i.node.Type == domain.NodeFolder {
		return os.ModeDir | 0o755
	}
	return 0o644
}

func (i *davInfo) ModTime() time.Time {
	if i.file != nil {
		if i.file.node.ID != "" {
			return i.file.node.UpdatedAt
		}
		return time.Now().UTC()
	}
	return i.node.UpdatedAt
}

func (i *davInfo) IsDir() bool {
	return i.node.Type == domain.NodeFolder
}

func (i *davInfo) Sys() any { return nil }

func (i *davInfo) ETag(context.Context) (string, error) {
	id := i.node.ID
	if i.file != nil {
		id = i.file.node.ID
	}
	if id == "" {
		return "", xwebdav.ErrNotImplemented
	}
	return `"` + id + `"`, nil
}

func (i *davInfo) ContentType(context.Context) (string, error) {
	if i.node.Type == domain.NodeFolder {
		return "inode/directory", nil
	}
	if i.file != nil && i.file.contentType != "" {
		return i.file.contentType, nil
	}
	if i.node.MimeType != "" {
		return i.node.MimeType, nil
	}
	if ct := mime.TypeByExtension(filepath.Ext(i.Name())); ct != "" {
		return ct, nil
	}
	return "application/octet-stream", nil
}

type davReadFile struct {
	fs   *driveFS
	ctx  context.Context
	node domain.Node
	cred s3gw.Credential
	path string

	mu        sync.Mutex
	offset    int64
	stream    *io.PipeReader
	cancel    context.CancelFunc
	closed    bool
	children  []os.FileInfo
	childNext int
}

func (fs *driveFS) newReadFile(ctx context.Context, node domain.Node, cred s3gw.Credential, path string) *davReadFile {
	return &davReadFile{fs: fs, ctx: ctx, node: node, cred: cred, path: path}
}

func (f *davReadFile) Stat() (os.FileInfo, error) {
	return &davInfo{node: f.node, name: f.node.Name}, nil
}

func (f *davReadFile) Write([]byte) (int, error) { return 0, os.ErrPermission }

func (f *davReadFile) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return 0, os.ErrClosed
	}
	if f.node.Type != domain.NodeFile {
		f.mu.Unlock()
		return 0, os.ErrInvalid
	}
	if f.offset >= f.node.Size {
		f.mu.Unlock()
		return 0, io.EOF
	}
	stream := f.stream
	if stream == nil {
		stream = f.startStreamLocked(f.offset)
		f.stream = stream
	}
	offset := f.offset
	f.mu.Unlock()

	n, err := stream.Read(p)

	f.mu.Lock()
	current := f.stream == stream
	if current {
		f.offset += int64(n)
	}
	offset = f.offset
	closed := f.closed
	f.mu.Unlock()

	if err == io.EOF && current && !closed && offset < f.node.Size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// startStreamLocked starts one ranged download for the current read offset.
// A single DownloadRange call streams the rest of the file, so large GET/COPY
// requests do not re-download the same Telegram part for every read call.
func (f *davReadFile) startStreamLocked(start int64) *io.PipeReader {
	ctx, cancel := context.WithCancel(f.ctx)
	pr, pw := io.Pipe()
	f.cancel = cancel
	go func() {
		_, err := f.fs.svc.DownloadNodeRange(ctx, f.node, pw, start, -1)
		cancel()
		_ = pw.CloseWithError(err)
	}()
	return pr
}

func (f *davReadFile) stopStreamLocked() {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	if f.stream != nil {
		_ = f.stream.Close()
		f.stream = nil
	}
}

func (f *davReadFile) Seek(offset int64, whence int) (int64, error) {
	if f.node.Type == domain.NodeFolder {
		return 0, os.ErrInvalid
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, os.ErrClosed
	}
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = f.offset + offset
	case io.SeekEnd:
		next = f.node.Size + offset
	default:
		return 0, os.ErrInvalid
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	f.offset = next
	f.stopStreamLocked()
	return next, nil
}

func (f *davReadFile) Readdir(count int) ([]os.FileInfo, error) {
	if f.node.Type != domain.NodeFolder {
		return nil, os.ErrInvalid
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, os.ErrClosed
	}
	if f.children == nil {
		children, err := f.fs.childInfos(f.ctx, f.node, f.cred, f.path)
		if err != nil {
			return nil, err
		}
		f.children = children
	}
	if count <= 0 {
		out := f.children[f.childNext:]
		f.childNext = len(f.children)
		return out, nil
	}
	if f.childNext >= len(f.children) {
		return nil, io.EOF
	}
	end := f.childNext + count
	if end > len(f.children) {
		end = len(f.children)
	}
	out := f.children[f.childNext:end]
	f.childNext = end
	return out, nil
}

func (f *davReadFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.stopStreamLocked()
	return nil
}

type davWriteFile struct {
	fs              *driveFS
	ctx             context.Context
	path            string
	parentID        string
	name            string
	contentType     string
	temp            *os.File
	body            *bodyState
	started         time.Time
	expectedSize    int64
	hasExpectedSize bool
	writeLimit      int64
	release         func()
	written         int64
	writeErr        error
	closed          bool
	closeErr        error
	node            domain.Node
}

func (f *davWriteFile) Stat() (os.FileInfo, error) {
	if f.closed && f.closeErr == nil {
		return &davInfo{node: f.node, name: f.name}, nil
	}
	return &davInfo{
		node: domain.Node{Name: f.name, Type: domain.NodeFile, MimeType: f.contentType},
		name: f.name,
		file: f,
	}, nil
}

func (f *davWriteFile) Read([]byte) (int, error) { return 0, os.ErrInvalid }

func (f *davWriteFile) Write(p []byte) (int, error) {
	if f.closed {
		return 0, os.ErrClosed
	}
	n, err := f.temp.Write(p)
	f.written += int64(n)
	if err == nil && f.writeLimit > 0 && f.written > f.writeLimit {
		err = app.ErrUploadSpace
		f.writeErr = err
	}
	if err != nil {
		f.writeErr = err
	}
	return n, err
}

func (f *davWriteFile) Readdir(int) ([]os.FileInfo, error) { return nil, os.ErrInvalid }

func (f *davWriteFile) Seek(int64, int) (int64, error) { return 0, os.ErrInvalid }

func (f *davWriteFile) Close() error {
	if f.closed {
		return f.closeErr
	}
	f.closed = true
	defer func() {
		_ = f.temp.Close()
		_ = os.Remove(f.temp.Name())
		if f.release != nil {
			f.release()
		}
	}()

	if f.writeErr != nil {
		f.closeErr = f.writeErr
		return f.closeErr
	}
	if f.body != nil {
		if err := f.body.get(); err != nil {
			f.closeErr = err
			return f.closeErr
		}
	}
	if err := f.ctx.Err(); err != nil {
		f.closeErr = err
		return f.closeErr
	}
	if f.hasExpectedSize && f.written != f.expectedSize {
		f.closeErr = fmt.Errorf("incomplete write: wrote %d of %d bytes", f.written, f.expectedSize)
		return f.closeErr
	}
	received := time.Now()
	if _, err := f.temp.Seek(0, io.SeekStart); err != nil {
		f.closeErr = err
		return f.closeErr
	}
	staged, err := f.fs.svc.StageObjectInFolder(f.ctx, f.parentID, uuid.NewString(), f.contentType, f.temp)
	if err != nil {
		f.closeErr = err
		return f.closeErr
	}
	if err := f.fs.svc.Nodes.Replace(f.ctx, staged.ID, f.name); err != nil {
		_ = f.fs.svc.Delete(f.ctx, staged.ID)
		f.closeErr = mapFSError(err)
		return f.closeErr
	}
	// Replace publishes the staged row under f.name and marks it ready; build
	// the response metadata from the staged node instead of re-reading the row.
	staged.Name = f.name
	staged.Status = domain.StatusReady
	staged.UpdatedAt = time.Now().UTC()
	f.node = staged
	if f.body != nil {
		app.LogGatewayUpload("webdav", staged, f.started, received)
	}
	cache := requestCacheFrom(f.ctx)
	cache.putNode(f.path, staged)
	cache.deleteList(f.parentID)
	return nil
}

func bodyStateFromContext(ctx context.Context) *bodyState {
	state, _ := ctx.Value(bodyStateContextKey{}).(*bodyState)
	return state
}
