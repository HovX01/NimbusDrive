package webdavgw

import (
	"testing"

	"github.com/vrc/nimbus/internal/domain"
)

func TestRequestCacheInvalidation(t *testing.T) {
	t.Run("invalidateNode", func(t *testing.T) {
		c := &requestCache{}
		c.putNode("/", domain.Node{ID: "root", Type: domain.NodeFolder})
		c.putNode("/a", domain.Node{ID: "a", Type: domain.NodeFolder})
		c.putNode("/a/child", domain.Node{ID: "child", Type: domain.NodeFile})
		c.putNode("/ab", domain.Node{ID: "ab", Type: domain.NodeFile})
		c.putMiss("/a")
		c.putMiss("/gone")
		c.putList("parent", nil)
		c.putList("a", nil)
		c.putNamespace("cred", domain.Node{ID: "ns"})

		c.invalidateNode("/a", "parent")

		if _, ok := c.getNode("/a"); ok {
			t.Fatal("invalidateNode kept the exact path")
		}
		if c.hasMiss("/a") {
			t.Fatal("invalidateNode kept a miss for the exact path")
		}
		if _, ok := c.getNode("/a/child"); !ok {
			t.Fatal("invalidateNode dropped a descendant")
		}
		if _, ok := c.getNode("/ab"); !ok {
			t.Fatal("invalidateNode dropped a sibling with a shared prefix")
		}
		if c.hasMiss("/gone") == false {
			t.Fatal("invalidateNode dropped an unrelated miss")
		}
		if _, ok := c.getList("parent"); ok {
			t.Fatal("invalidateNode kept the caller parent list")
		}
		if _, ok := c.getList("a"); !ok {
			t.Fatal("invalidateNode dropped the node's own listing")
		}
		if node, ok := c.getNamespace("cred"); !ok || node.ID != "ns" {
			t.Fatalf("invalidateNode dropped namespace cache: %+v %v", node, ok)
		}
	})

	t.Run("invalidateTree", func(t *testing.T) {
		c := &requestCache{}
		for _, node := range []domain.Node{
			{ID: "root", Type: domain.NodeFolder},
			{ID: "a", Type: domain.NodeFolder},
			{ID: "child", Type: domain.NodeFile},
			{ID: "sub", Type: domain.NodeFolder},
			{ID: "leaf", Type: domain.NodeFile},
			{ID: "ab", Type: domain.NodeFile},
		} {
			switch node.ID {
			case "root":
				c.putNode("/", node)
			case "a":
				c.putNode("/a", node)
			case "child":
				c.putNode("/a/child", node)
			case "sub":
				c.putNode("/a/sub", node)
			case "leaf":
				c.putNode("/a/sub/leaf", node)
			case "ab":
				c.putNode("/ab", node)
			}
		}
		c.putMiss("/a/missing")
		c.putMiss("/a/sub/missing")
		c.putMiss("/gone")
		c.putList("a", nil)
		c.putList("child", nil)
		c.putList("sub", nil)
		c.putList("root", nil)
		c.putList("other", nil)
		c.putNamespace("cred", domain.Node{ID: "ns"})

		c.invalidateTree("/a", "root")

		for _, key := range []string{"/a", "/a/child", "/a/sub", "/a/sub/leaf"} {
			if _, ok := c.getNode(key); ok {
				t.Fatalf("invalidateTree kept node %q", key)
			}
		}
		for _, key := range []string{"/a/missing", "/a/sub/missing"} {
			if c.hasMiss(key) {
				t.Fatalf("invalidateTree kept miss %q", key)
			}
		}
		if _, ok := c.getNode("/ab"); !ok {
			t.Fatal("invalidateTree dropped sibling /ab")
		}
		if _, ok := c.getNode("/"); !ok {
			t.Fatal("invalidateTree dropped parent /")
		}
		if !c.hasMiss("/gone") {
			t.Fatal("invalidateTree dropped unrelated miss")
		}
		for _, id := range []string{"a", "child", "sub", "root"} {
			if _, ok := c.getList(id); ok {
				t.Fatalf("invalidateTree kept list %q", id)
			}
		}
		if _, ok := c.getList("other"); !ok {
			t.Fatal("invalidateTree dropped unrelated list")
		}
		if node, ok := c.getNamespace("cred"); !ok || node.ID != "ns" {
			t.Fatalf("invalidateTree dropped namespace cache: %+v %v", node, ok)
		}
	})

	t.Run("putChildren", func(t *testing.T) {
		c := &requestCache{}
		c.putMiss("/dir/a.txt")
		c.putMiss("/dir/untouched.txt")
		c.putChildren("/dir", []domain.Node{
			{ID: "a", Name: "a.txt", Type: domain.NodeFile},
			{ID: "sub", Name: "sub", Type: domain.NodeFolder},
		})
		if node, ok := c.getNode("/dir/a.txt"); !ok || node.ID != "a" {
			t.Fatalf("putChildren a.txt = %+v ok=%v", node, ok)
		}
		if node, ok := c.getNode("/dir/sub"); !ok || node.ID != "sub" {
			t.Fatalf("putChildren sub = %+v ok=%v", node, ok)
		}
		if c.hasMiss("/dir/a.txt") {
			t.Fatal("putChildren kept stale miss for listed child")
		}
		if !c.hasMiss("/dir/untouched.txt") {
			t.Fatal("putChildren dropped unrelated miss")
		}
	})

	t.Run("nilReceiver", func(t *testing.T) {
		var c *requestCache
		c.putNode("/a", domain.Node{ID: "a"})
		c.putMiss("/b")
		c.putList("p", nil)
		c.deleteList("p")
		c.putNamespace("cred", domain.Node{ID: "ns"})
		c.putChildren("/d", []domain.Node{{Name: "a", ID: "a"}})
		c.invalidateNode("/a", "p")
		c.invalidateTree("/a", "p")
		if _, ok := c.getNode("/a"); ok {
			t.Fatal("nil cache returned a node")
		}
		if c.hasMiss("/b") {
			t.Fatal("nil cache had a miss")
		}
		if _, ok := c.getList("p"); ok {
			t.Fatal("nil cache returned a list")
		}
		if _, ok := c.getNamespace("cred"); ok {
			t.Fatal("nil cache returned a namespace")
		}
	})
}
