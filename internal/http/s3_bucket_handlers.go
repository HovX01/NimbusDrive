package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
)

// credentialForBucketAdmin resolves the credential a bucket admin request
// targets: the one named by credentialID, or the primary credential when
// omitted (the historical behaviour, so existing URLs keep working).
func (s *Server) credentialForBucketAdmin(w http.ResponseWriter, r *http.Request, credentialID string) (s3gw.Credential, bool) {
	cfg, err := s3gw.Load(s.svc.DataDir, false, "us-east-1")
	if err != nil {
		writeErr(w, err)
		return s3gw.Credential{}, false
	}
	if strings.TrimSpace(credentialID) == "" {
		return cfg.Primary(), true
	}
	cred, ok := cfg.CredentialByID(strings.TrimSpace(credentialID))
	if !ok {
		writeErr(w, fmt.Errorf("%w: credential %q not found", domain.ErrNotFound, credentialID))
		return s3gw.Credential{}, false
	}
	return cred, true
}

func (s *Server) listS3Buckets(w http.ResponseWriter, r *http.Request) {
	cfg, err := s3gw.Load(s.svc.DataDir, false, "us-east-1")
	if err != nil {
		writeErr(w, err)
		return
	}
	buckets, err := s3gw.ListAllBuckets(r.Context(), s.svc, cfg)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": buckets})
}

func (s *Server) createS3Bucket(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string `json:"name"`
		CredentialID string `json:"credential_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	cred, ok := s.credentialForBucketAdmin(w, r, body.CredentialID)
	if !ok {
		return
	}
	bucket, err := s3gw.CreateBucketFor(r.Context(), s.svc, cred, body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, bucket)
}

func (s *Server) listS3BucketObjects(w http.ResponseWriter, r *http.Request) {
	bucket := chi.URLParam(r, "bucket")
	cred, ok := s.credentialForBucketAdmin(w, r, r.URL.Query().Get("credential_id"))
	if !ok {
		return
	}
	objects, err := s3gw.ListBucketObjectsFor(r.Context(), s.svc, cred, bucket)
	if err != nil {
		writeErr(w, err)
		return
	}
	if objects == nil {
		objects = []s3gw.ObjectInfo{}
	}
	remote := "nimbus"
	if !cred.Primary && cred.Label != "" {
		remote = "nimbus-" + strings.ToLower(strings.Join(strings.Fields(cred.Label), "-"))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":        bucket,
		"credential_id": cred.ID,
		"items":         objects,
		"upload":        "rclone copy ./file.txt " + remote + ":" + bucket + "/",
	})
}
