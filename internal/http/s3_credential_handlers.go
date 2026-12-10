package httpserver

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
)

// createS3Credential adds a keypair with its own isolated bucket namespace.
// The response carries the new secret key exactly once; save it somewhere
// safe (it also remains visible in Settings to signed-in admins, like the
// primary keypair).
func (s *Server) createS3Credential(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label    string `json:"label"`
		ReadOnly bool   `json:"read_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	cfg, cred, err := s3gw.CreateCredential(s.svc.DataDir, body.Label, body.ReadOnly)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s3CredentialView(cfg, cred))
}

// rotateS3Credential replaces one credential's keypair. The primary
// credential can be rotated here too, using its id ("primary").
func (s *Server) rotateS3Credential(w http.ResponseWriter, r *http.Request) {
	cfg, cred, err := s3gw.RotateCredential(s.svc.DataDir, chi.URLParam(r, "credentialID"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s3CredentialView(cfg, cred))
}

// deleteS3Credential revokes a credential's keys. Its bucket folders are
// left in place (see the s3gw package comment); the primary credential
// cannot be deleted.
func (s *Server) deleteS3Credential(w http.ResponseWriter, r *http.Request) {
	if _, err := s3gw.DeleteCredential(s.svc.DataDir, chi.URLParam(r, "credentialID")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
