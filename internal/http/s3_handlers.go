package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/vrc/nimbus/internal/domain"
	"github.com/vrc/nimbus/internal/s3gw"
)

// s3Endpoint builds the gateway URL clients should point at, by swapping the API
// port for the gateway port on the request host.
func (s *Server) s3Endpoint(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || (forwardedHeadersTrusted(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
		scheme = "https"
	}
	host := r.Host
	if s.s3Port != "" {
		if h, _, ok := strings.Cut(host, ":"); ok {
			host = h
		}
		host = host + ":" + s.s3Port
	}
	return scheme + "://" + host
}

// s3CredentialView is one credential as shown in Settings. The legacy
// access_key/secret_key fields at the top level mirror the primary entry.
func s3CredentialView(cfg s3gw.Config, cred s3gw.Credential) map[string]any {
	primary := cfg.Primary()
	return map[string]any{
		"id":         cred.ID,
		"label":      cred.Label,
		"access_key": cred.AccessKey,
		"secret_key": cred.SecretKey,
		"read_only":  cred.ReadOnly,
		"primary":    cred.Primary || cred.ID == primary.ID,
	}
}

func s3CredentialsView(cfg s3gw.Config) []map[string]any {
	out := make([]map[string]any, 0, len(cfg.Credentials))
	for _, cred := range cfg.Credentials {
		out = append(out, s3CredentialView(cfg, cred))
	}
	return out
}

func (s *Server) getS3Settings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s3gw.Load(s.svc.DataDir, false, "us-east-1")
	if err != nil {
		writeErr(w, err)
		return
	}
	endpoint := s.s3Endpoint(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":     cfg.Enabled,
		"region":      cfg.Region,
		"access_key":  cfg.AccessKey,
		"secret_key":  cfg.SecretKey,
		"credentials": s3CredentialsView(cfg),
		"endpoint":    endpoint,
		"rclone": fmt.Sprintf(
			"[nimbus]\ntype = s3\nprovider = Other\nenv_auth = false\naccess_key_id = %s\nsecret_access_key = %s\nregion = %s\nendpoint = %s\npath_style_address = true",
			cfg.AccessKey, cfg.SecretKey, cfg.Region, endpoint,
		),
	})
}

func (s *Server) saveS3Settings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Region     string `json:"region"`
		Regenerate bool   `json:"regenerate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	cfg, err := s3gw.Load(s.svc.DataDir, false, "us-east-1")
	if err != nil {
		writeErr(w, err)
		return
	}
	if region := strings.TrimSpace(body.Region); region != "" {
		cfg.Region = region
	}
	if body.Regenerate {
		cfg, err = s3gw.Rotate(s.svc.DataDir, cfg)
		if err != nil {
			writeErr(w, err)
			return
		}
	} else if err := s3gw.Save(s.svc.DataDir, cfg); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":     cfg.Enabled,
		"region":      cfg.Region,
		"access_key":  cfg.AccessKey,
		"secret_key":  cfg.SecretKey,
		"credentials": s3CredentialsView(cfg),
		"endpoint":    s.s3Endpoint(r),
	})
}
