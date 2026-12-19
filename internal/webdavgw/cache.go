package webdavgw

import (
	"context"
	"path"
	"strings"
	"sync"

	"github.com/vrc/nimbus/internal/domain"
)

// requestCache holds metadata resolved during one HTTP request. WebDAV clients
// (and x/net/webdav itself) often resolve the same paths many times in a single
// request: a PROPFIND depth 1 stats a directory, opens it three times to build
// its property set, and walks every child. Caching successful lookups,
// directory listings and misses per request removes that N+1 database work
// without caching stale metadata across requests. Mutating fs methods
// invalidate the affected paths/lists.
type requestCache struct {
	mu     sync.RWMutex
	nodes  map[string]domain.Node   // canonical slash path -> node
	lists  map[string][]domain.Node // parent node ID -> children
	misses map[string]struct{}      // canonical slash path known absent
	ns     map[string]domain.Node   // credential namespace ID -> root node
}

type requestCacheContextKey struct{}

func withRequestCache(ctx context.Context) context.Context {
	// Maps are allocated lazily on first write: file GET/PUT requests only
	// touch nodes/misses, while directory listings also need lists/ns.
	return context.WithValue(ctx, requestCacheContextKey{}, &requestCache{})
}

func requestCacheFrom(ctx context.Context) *requestCache {
	if ctx == nil {
		return nil
	}
	cache, _ := ctx.Value(requestCacheContextKey{}).(*requestCache)
	return cache
}

func (c *requestCache) getNode(key string) (domain.Node, bool) {
	if c == nil {
		return domain.Node{}, false
	}
	c.mu.RLock()
	node, ok := c.nodes[key]
	c.mu.RUnlock()
	return node, ok
}

func (c *requestCache) hasMiss(key string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	_, ok := c.misses[key]
	c.mu.RUnlock()
	return ok
}

func (c *requestCache) putMiss(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.misses == nil {
		c.misses = make(map[string]struct{})
	}
	c.misses[key] = struct{}{}
	c.mu.Unlock()
}

func (c *requestCache) putNode(key string, node domain.Node) {
	if c == nil || node.ID == "" {
		return
	}
	c.mu.Lock()
	if c.nodes == nil {
		c.nodes = make(map[string]domain.Node)
	}
	c.nodes[key] = node
	delete(c.misses, key)
	c.mu.Unlock()
}

func (c *requestCache) getNamespace(namespaceID string) (domain.Node, bool) {
	if c == nil {
		return domain.Node{}, false
	}
	c.mu.RLock()
	node, ok := c.ns[namespaceID]
	c.mu.RUnlock()
	return node, ok
}

func (c *requestCache) putNamespace(namespaceID string, node domain.Node) {
	if c == nil || node.ID == "" || namespaceID == "" {
		return
	}
	c.mu.Lock()
	if c.ns == nil {
		c.ns = make(map[string]domain.Node)
	}
	c.ns[namespaceID] = node
	c.mu.Unlock()
}

func (c *requestCache) getList(parentID string) ([]domain.Node, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.RLock()
	nodes, ok := c.lists[parentID]
	c.mu.RUnlock()
	return nodes, ok
}

func (c *requestCache) putList(parentID string, nodes []domain.Node) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.lists == nil {
		c.lists = make(map[string][]domain.Node)
	}
	c.lists[parentID] = nodes
	c.mu.Unlock()
}

func (c *requestCache) deleteList(parentID string) {
	if c == nil || parentID == "" {
		return
	}
	c.mu.Lock()
	delete(c.lists, parentID)
	c.mu.Unlock()
}

// putChildren records the children returned by a directory listing so the
// walker's subsequent Stat/OpenFile calls hit the cache instead of querying
// each child again.
func (c *requestCache) putChildren(dirPath string, nodes []domain.Node) {
	if c == nil || len(nodes) == 0 {
		return
	}
	c.mu.Lock()
	if c.nodes == nil {
		c.nodes = make(map[string]domain.Node)
	}
	for _, n := range nodes {
		if n.Name == "" {
			continue
		}
		key := path.Join(dirPath, n.Name)
		c.nodes[key] = n
		delete(c.misses, key)
	}
	c.mu.Unlock()
}

// invalidateNode drops a single path and any cached listing for the given
// parents. It is used by file-level mutations that cannot affect descendants.
func (c *requestCache) invalidateNode(p string, parentIDs ...string) {
	if c == nil {
		return
	}
	if p == "" {
		p = "/"
	}
	c.mu.Lock()
	delete(c.nodes, p)
	delete(c.misses, p)
	for _, id := range parentIDs {
		delete(c.lists, id)
	}
	c.mu.Unlock()
}

// invalidateTree removes a path, its descendants, and cached listings for
// them. parentIDs lets callers also drop listings of folders whose direct
// children changed. Used for directory deletion/rename/move.
func (c *requestCache) invalidateTree(p string, parentIDs ...string) {
	if c == nil {
		return
	}
	if p == "" {
		p = "/"
	}
	prefix := p + "/"
	if p == "/" {
		prefix = "/"
	}
	c.mu.Lock()
	for key, node := range c.nodes {
		if key == p || strings.HasPrefix(key, prefix) {
			delete(c.nodes, key)
			delete(c.lists, node.ID)
		}
	}
	for key := range c.misses {
		if key == p || strings.HasPrefix(key, prefix) {
			delete(c.misses, key)
		}
	}
	for _, id := range parentIDs {
		delete(c.lists, id)
	}
	c.mu.Unlock()
}

func canonicalPath(parts []string) string {
	if len(parts) == 0 {
		return "/"
	}
	return "/" + strings.Join(parts, "/")
}

func parentPath(parts []string) string {
	if len(parts) <= 1 {
		return "/"
	}
	return "/" + strings.Join(parts[:len(parts)-1], "/")
}
