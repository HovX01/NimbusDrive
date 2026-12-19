package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/vrc/nimbus/internal/domain"
)

func TestReplaceRefreshesSearchIndexInSameTransaction(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "replace.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.PrepareSearch(ctx); err != nil {
		t.Fatal(err)
	}
	parent := "root"
	old, err := st.Create(ctx, domain.Node{
		ParentID: &parent, Name: "doc.txt", Type: domain.NodeFile,
		MimeType: "text/plain", Size: 3, Status: domain.StatusReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := st.Create(ctx, domain.Node{
		ParentID: &parent, Name: "staged-id", Type: domain.NodeFile,
		MimeType: "text/plain", Size: 4, Status: domain.StatusPending,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Replace(ctx, staged.ID, "doc.txt"); err != nil {
		t.Fatal(err)
	}

	hits, err := st.Search(ctx, "doc", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != staged.ID {
		t.Fatalf("search hits = %+v, want only staged node %s (old %s removed)", hits, staged.ID, old.ID)
	}
	node, err := st.Get(ctx, staged.ID)
	if err != nil {
		t.Fatal(err)
	}
	if node.Name != "doc.txt" || node.Status != domain.StatusReady {
		t.Fatalf("published node = %+v", node)
	}
}
