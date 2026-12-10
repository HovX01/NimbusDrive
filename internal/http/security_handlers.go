package httpserver

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

// webAuthnContext derives the RP ID (host without port) and allowed origins
// from the request. The Origin header is trusted only as an additional
// allowed origin — the RP ID always comes from the Host the server was
// reached on, and browsers enforce that the RP ID suffix-matches the origin.
func webAuthnContext(r *http.Request) app.WebAuthnRP {
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	origins := []string{scheme + "://" + r.Host}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && origin != "null" {
		found := false
		for _, o := range origins {
			if o == origin {
				found = true
			}
		}
		if !found {
			origins = append(origins, origin)
		}
	}
	return app.WebAuthnRP{ID: host, Origins: origins}
}

func clientIP(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// alertLoginSuccess reports a successful login to the owner's Telegram
// (the Settings → Security alert destination) with the resolved client
// IP. The IP comes from the IP guard middleware stash when present, else
// the proxy-resolved RemoteAddr (realIPMiddleware rewrites it before any
// handler runs, so forwarded headers are only honored from trusted
// proxies). Sending is async in the notifier, so this never delays the
// login response.
func (s *Server) alertLoginSuccess(r *http.Request, method string) {
	if s.svc == nil {
		return
	}
	ip := CurrentIP(r.Context())
	if ip == "" {
		ip = clientIP(r)
	}
	s.svc.AlertLoginSuccess(method, ip, r.UserAgent())
}

type credentialVerifyRequest struct {
	ChallengeID string          `json:"challenge_id"`
	Credential  json.RawMessage `json:"credential"`
}

func decodeCredentialVerify(w http.ResponseWriter, r *http.Request) (credentialVerifyRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var body credentialVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ChallengeID == "" || len(body.Credential) == 0 {
		writeErr(w, fmt.Errorf("%w: challenge_id and credential required", domain.ErrValidation))
		return body, false
	}
	return body, true
}

// --- public (outside the access-key gate): passkey / TOTP unlock login ---

func (s *Server) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	options, challengeID, err := s.svc.BeginPasskeyLogin(webAuthnContext(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challenge_id": challengeID, "options": options})
}

func (s *Server) passkeyLoginVerify(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeCredentialVerify(w, r)
	if !ok {
		return
	}
	token, err := s.svc.FinishPasskeyLogin(r.Context(), webAuthnContext(r), body.ChallengeID, body.Credential)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.alertLoginSuccess(r, app.LoginMethodPasskey)
	writeJSON(w, http.StatusOK, map[string]string{"unlock_token": token})
}

func (s *Server) totpLoginVerify(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Code) == "" {
		writeErr(w, fmt.Errorf("%w: code required", domain.ErrValidation))
		return
	}
	token, err := s.svc.VerifyTOTPUnlock(r.Context(), body.Code, clientIP(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.alertLoginSuccess(r, app.LoginMethodTOTP)
	writeJSON(w, http.StatusOK, map[string]string{"unlock_token": token})
}

// --- authenticated management (session required) ---

func (s *Server) securityStatus(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	passkeys, err := s.svc.ListPasskeys(r.Context(), profile.TelegramID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if passkeys == nil {
		passkeys = []domain.PasskeyCredential{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"passkeys":     passkeys,
		"totp_enabled": s.svc.TOTPEnabledFor(r.Context(), profile.TelegramID),
	})
}

func (s *Server) passkeyRegisterOptions(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	options, challengeID, err := s.svc.BeginPasskeyRegistration(r.Context(), profile, webAuthnContext(r), body.Name)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challenge_id": challengeID, "options": options})
}

func (s *Server) passkeyRegisterVerify(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	body, ok := decodeCredentialVerify(w, r)
	if !ok {
		return
	}
	cred, err := s.svc.FinishPasskeyRegistration(r.Context(), profile, webAuthnContext(r), body.ChallengeID, body.Credential)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cred)
}

func (s *Server) renamePasskey(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if err := s.svc.RenamePasskey(r.Context(), profile.TelegramID, chi.URLParam(r, "id"), body.Name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DeletePasskey(r.Context(), profile.TelegramID, chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) totpEnrollOptions(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	challengeID, secret, otpauth, err := s.svc.BeginTOTPEnrollment(r.Context(), profile)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"challenge_id": challengeID,
		"secret":       secret,
		"otpauth_uri":  otpauth,
	})
}

func (s *Server) totpEnrollVerify(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		ChallengeID string `json:"challenge_id"`
		Code        string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if err := s.svc.ConfirmTOTPEnrollment(r.Context(), profile, body.ChallengeID, body.Code); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "enabled"})
}

func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	profile, err := s.svc.Me(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if err := s.svc.DisableTOTP(r.Context(), profile, body.Code); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "disabled"})
}
