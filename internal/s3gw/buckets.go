package s3gw

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

// BucketInfo is a bucket as seen by S3 clients, with drive-side metadata.
// CredentialID/CredentialLabel identify the owning credential; the same
// Name may appear once per credential.
type BucketInfo struct {
	Name            string    `json:"name"`
	CreatedAt       time.Time `json:"created_at"`
	CredentialID    string    `json:"credential_id,omitempty"`
	CredentialLabel string    `json:"credential_label,omitempty"`
	Primary         bool      `json:"primary,omitempty"`
}

// ObjectInfo is one stored object keyed by its full S3 key.
type ObjectInfo struct {
	Key      string    `json:"key"`
	Size     int64     `json:"size"`
	MimeType string    `json:"mime_type"`
	Modified time.Time `json:"modified"`
}

func bucketInfoFor(cred Credential, n domain.Node) BucketInfo {
	return BucketInfo{
		Name: n.Name, CreatedAt: n.CreatedAt,
		CredentialID: cred.namespaceKey(), CredentialLabel: cred.Label,
		Primary: cred.isPrimary(),
	}
}

// ListBuckets returns every bucket in the primary namespace (top-level
// drive folders), as before multiple credentials existed.
func ListBuckets(ctx context.Context, svc *app.Services) ([]BucketInfo, error) {
	return ListBucketsFor(ctx, svc, primaryCredential())
}

// ListBucketsFor returns the buckets owned by cred. A credential that has
// not created any bucket yet simply returns an empty list. Per-credential
// container folders never leak into the primary listing.
func ListBucketsFor(ctx context.Context, svc *app.Services, cred Credential) ([]BucketInfo, error) {
	parentID, err := namespaceParentID(ctx, svc, cred, false)
	if errors.Is(err, domain.ErrNotFound) {
		return []BucketInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	nodes, err := svc.List(ctx, parentID)
	if err != nil {
		return nil, err
	}
	out := make([]BucketInfo, 0, len(nodes))
	for _, n := range nodes {
		if n.Type != domain.NodeFolder {
			continue
		}
		if cred.isPrimary() && strings.HasPrefix(n.Name, containerFolderPrefix) {
			continue
		}
		out = append(out, bucketInfoFor(cred, n))
	}
	return out, nil
}

// ListAllBuckets returns every credential's buckets (admin view). Buckets
// with the same name under different credentials are listed separately.
func ListAllBuckets(ctx context.Context, svc *app.Services, cfg Config) ([]BucketInfo, error) {
	cfg.normalize()
	if len(cfg.Credentials) == 0 {
		cfg.Credentials = []Credential{cfg.Primary()}
	}
	out := []BucketInfo{}
	for _, cred := range cfg.Credentials {
		buckets, err := ListBucketsFor(ctx, svc, cred)
		if err != nil {
			return nil, err
		}
		out = append(out, buckets...)
	}
	return out, nil
}

// CreateBucket creates a bucket in the primary namespace.
func CreateBucket(ctx context.Context, svc *app.Services, name string) (BucketInfo, error) {
	return CreateBucketFor(ctx, svc, primaryCredential(), name)
}

// CreateBucketFor creates a bucket under S3 bucket naming rules inside
// cred's namespace, making the credential's container folder on first use.
func CreateBucketFor(ctx context.Context, svc *app.Services, cred Credential, name string) (BucketInfo, error) {
	name = strings.TrimSpace(name)
	if err := ValidateBucketName(name); err != nil {
		return BucketInfo{}, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	parentID, err := namespaceParentID(ctx, svc, cred, true)
	if err != nil {
		return BucketInfo{}, err
	}
	if _, err := svc.Nodes.FindChildByName(ctx, parentID, name); err == nil {
		return BucketInfo{}, fmt.Errorf("%w: bucket %q already exists", domain.ErrConflict, name)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return BucketInfo{}, err
	}
	node, err := svc.MkdirInFolder(ctx, parentID, name)
	if err != nil {
		return BucketInfo{}, err
	}
	return bucketInfoFor(cred, node), nil
}

// ListBucketObjects lists every ready file under a primary-namespace bucket.
func ListBucketObjects(ctx context.Context, svc *app.Services, bucket string) ([]ObjectInfo, error) {
	return ListBucketObjectsFor(ctx, svc, primaryCredential(), bucket)
}

// ListBucketObjectsFor lists every ready file under bucket in cred's
// namespace, keyed by full path.
func ListBucketObjectsFor(ctx context.Context, svc *app.Services, cred Credential, bucket string) ([]ObjectInfo, error) {
	bNode, err := bucketNodeIn(ctx, svc, cred, bucket)
	if err != nil {
		return nil, err
	}
	var out []ObjectInfo
	if err := walkTree(ctx, svc, bNode.ID, "", func(key string, n domain.Node) {
		out = append(out, ObjectInfo{Key: key, Size: n.Size, MimeType: n.MimeType, Modified: n.UpdatedAt})
	}); err != nil {
		return nil, err
	}
	return out, nil
}
