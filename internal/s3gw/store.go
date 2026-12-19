package s3gw

import (
	"context"
	"errors"
	"strings"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

func splitFirst(p string) (string, string) {
	if i := strings.Index(p, "/"); i >= 0 {
		return p[:i], p[i+1:]
	}
	return p, ""
}

// splitKey splits an object key into its folder path and file name.
func splitKey(key string) (string, string) {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i], key[i+1:]
	}
	return "", key
}

func splitSegments(path string) []string {
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

// splitPrefix turns a list prefix into the folder it resolves to plus the
// remaining literal name filter (only used with a delimiter).
func splitPrefix(prefix string) (folderKey, literal string) {
	if prefix == "" {
		return "", ""
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.TrimSuffix(prefix, "/"), ""
	}
	if i := strings.LastIndex(prefix, "/"); i >= 0 {
		return prefix[:i], prefix[i+1:]
	}
	return "", prefix
}

func joinKey(folder, name string) string {
	if folder == "" {
		return name
	}
	return folder + "/" + name
}

// primaryCredential is the zero-value credential used by legacy helpers:
// its namespace is the drive root, exactly as before multiple credentials.
func primaryCredential() Credential {
	return Credential{ID: PrimaryCredentialID, Label: "Primary", Primary: true}
}

// namespaceParentID resolves the folder that holds cred's buckets: the root
// for the primary credential, or the ".s3-<id>" container for others. With
// create=false a missing container is ErrNotFound (the credential simply
// has no buckets yet); with create=true it is made like mkdir -p.
func namespaceParentID(ctx context.Context, svc *app.Services, cred Credential, create bool) (string, error) {
	container := cred.namespaceFolder()
	if container == "" {
		return rootID, nil
	}
	node, err := svc.Nodes.FindChildByName(ctx, rootID, container)
	switch {
	case err == nil:
		if node.Type != domain.NodeFolder {
			return "", domain.ErrConflict
		}
		return node.ID, nil
	case errors.Is(err, domain.ErrNotFound) && !create:
		return "", err
	case errors.Is(err, domain.ErrNotFound):
		child, err := svc.MkdirInFolder(ctx, rootID, container)
		if errors.Is(err, domain.ErrConflict) {
			child, err = svc.Nodes.FindChildByName(ctx, rootID, container)
		}
		if err != nil {
			return "", err
		}
		if child.Type != domain.NodeFolder {
			return "", domain.ErrConflict
		}
		return child.ID, nil
	default:
		return "", err
	}
}

// bucketNodeIn resolves a bucket name to its folder node inside cred's
// namespace. Two credentials can therefore own buckets with the same name;
// each resolves to a different folder.
func bucketNodeIn(ctx context.Context, svc *app.Services, cred Credential, bucket string) (domain.Node, error) {
	if cred.isPrimary() && strings.HasPrefix(bucket, containerFolderPrefix) {
		return domain.Node{}, domain.ErrNotFound
	}
	parentID, err := namespaceParentID(ctx, svc, cred, false)
	if err != nil {
		return domain.Node{}, err
	}
	node, err := svc.Nodes.FindChildByName(ctx, parentID, bucket)
	if err != nil {
		return domain.Node{}, err
	}
	if node.Type != domain.NodeFolder {
		return domain.Node{}, domain.ErrNotFound
	}
	return node, nil
}

// bucketNodeOf resolves a bucket name to its top-level folder node in the
// primary namespace. Prefer bucketNodeIn for credential-aware callers.
func bucketNodeOf(ctx context.Context, svc *app.Services, bucket string) (domain.Node, error) {
	return bucketNodeIn(ctx, svc, primaryCredential(), bucket)
}

// resolveFolder walks an existing folder path, failing if any segment is missing.
func (s *Server) resolveFolder(ctx context.Context, startID, path string) (domain.Node, error) {
	node, err := s.svc.Nodes.Get(ctx, startID)
	if err != nil {
		return domain.Node{}, err
	}
	for _, seg := range splitSegments(path) {
		child, err := s.svc.Nodes.FindChildByName(ctx, node.ID, seg)
		if err != nil {
			return domain.Node{}, err
		}
		if child.Type != domain.NodeFolder {
			return domain.Node{}, domain.ErrNotFound
		}
		node = child
	}
	return node, nil
}

// ensureFolderPath creates missing folders like mkdir -p and returns the leaf.
func (s *Server) ensureFolderPath(ctx context.Context, startID, path string) (domain.Node, error) {
	node, err := s.svc.Nodes.Get(ctx, startID)
	if err != nil {
		return domain.Node{}, err
	}
	for _, seg := range splitSegments(path) {
		child, err := s.svc.Nodes.FindChildByName(ctx, node.ID, seg)
		switch {
		case err == nil:
			if child.Type != domain.NodeFolder {
				return domain.Node{}, errors.New("path segment is not a folder: " + seg)
			}
			node = child
		case errors.Is(err, domain.ErrNotFound):
			child, err = s.svc.MkdirInFolder(ctx, node.ID, seg)
			if errors.Is(err, domain.ErrConflict) {
				child, err = s.svc.Nodes.FindChildByName(ctx, node.ID, seg)
			}
			if err != nil {
				return domain.Node{}, err
			}
			if child.Type != domain.NodeFolder {
				return domain.Node{}, domain.ErrConflict
			}
			node = child
		default:
			return domain.Node{}, err
		}
	}
	return node, nil
}

// lookupObject resolves a full object key to its node (file or folder).
func (s *Server) lookupObject(ctx context.Context, bucket, key string) (domain.Node, error) {
	if err := validateObjectKey(key); err != nil {
		return domain.Node{}, err
	}
	bNode, err := bucketNodeIn(ctx, s.svc, s.cred, bucket)
	if err != nil {
		return domain.Node{}, err
	}
	folderPath, name := splitKey(key)
	folder, err := s.resolveFolder(ctx, bNode.ID, folderPath)
	if err != nil {
		return domain.Node{}, err
	}
	return s.svc.Nodes.FindChildByName(ctx, folder.ID, name)
}

// walkTree visits every ready file under nodeID, reporting full keys.
func walkTree(ctx context.Context, svc *app.Services, nodeID, keyPrefix string, fn func(key string, n domain.Node)) error {
	children, err := svc.List(ctx, nodeID)
	if err != nil {
		return err
	}
	for _, c := range children {
		key := joinKey(keyPrefix, c.Name)
		if c.Type == domain.NodeFolder {
			if err := walkTree(ctx, svc, c.ID, key, fn); err != nil {
				return err
			}
			continue
		}
		if c.Status != domain.StatusReady {
			continue
		}
		fn(key, c)
	}
	return nil
}
