package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/domain"
)

// --- trusted-proxy real IP ---
//
// chi's middleware.RealIP blindly trusts X-Forwarded-For from anyone, which
// would let an attacker spoof a whitelisted IP. Instead forwarding headers
// are honored only when the direct peer is a trusted proxy
// (NIMBUS_TRUSTED_PROXIES; loopback + private ranges by default), and the
// chain is walked right-to-left. See app.ResolveClientIP.

func (s *Server) trustedProxies() []netip.Prefix {
	if s.svc != nil && s.svc.IPGuard != nil {
		// Non-nil wins (including an explicitly empty UI list = trust
		// nobody); nil means unset and falls through to env/defaults.
		if trusted := s.svc.IPGuard.CurrentTrustedProxies(); trusted != nil {
			return trusted
		}
	}
	if len(s.trustedProxyList) > 0 {
		return s.trustedProxyList
	}
	return app.DefaultTrustedProxyPrefixes()
}

type forwardedTrustKey struct{}

// forwardedHeadersTrusted reports whether the direct peer was a trusted
// proxy (stashed by realIPMiddleware before it rewrites RemoteAddr), i.e.
// whether X-Forwarded-* / X-Real-IP style headers may be believed at all.
// Outside the router (direct handler calls in tests) it defaults to false.
func forwardedHeadersTrusted(r *http.Request) bool {
	v, _ := r.Context().Value(forwardedTrustKey{}).(bool)
	return v
}

func trustedProxyPeer(remoteAddr string, prefixes []netip.Prefix) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) realIPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trusted := trustedProxyPeer(r.RemoteAddr, s.trustedProxies())
		ctx := context.WithValue(r.Context(), forwardedTrustKey{}, trusted)
		r = r.WithContext(ctx)
		ip := app.ResolveClientIP(r, s.trustedProxies())
		if ip != "" && ip != r.RemoteAddr {
			port := ""
			if _, p, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				port = p
			}
			if port == "" {
				port = "0"
			}
			if strings.Contains(ip, ":") {
				r.RemoteAddr = "[" + ip + "]:" + port
			} else {
				r.RemoteAddr = ip + ":" + port
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- IP guard gate ---

type ipGuardContextKey struct{}

// CurrentIP returns the resolved client IP stashed by the IP guard middleware.
func CurrentIP(ctx context.Context) string {
	if v, ok := ctx.Value(ipGuardContextKey{}).(string); ok {
		return v
	}
	return ""
}

// ipGuardApplies reports whether a request is subject to IP tracking:
// API calls only (the SPA shell, health checks, docs and public share
// downloads stay reachable), never CORS preflights.
func ipGuardApplies(r *http.Request) bool {
	if r.Method == http.MethodOptions {
		return false
	}
	path := r.URL.Path
	if path != "/api/v1" && !strings.HasPrefix(path, "/api/v1/") {
		return false
	}
	// Public share links are capability URLs for anyone the owner shared
	// with; whitelisting would break sharing.
	if strings.HasPrefix(path, "/api/v1/share/") {
		return false
	}
	return true
}

func (s *Server) ipGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guard := (*app.IPGuard)(nil)
		if s.svc != nil {
			guard = s.svc.IPGuard
		}
		if guard == nil || !guard.Enabled() || !ipGuardApplies(r) {
			next.ServeHTTP(w, r)
			return
		}
		ip := clientIP(r)
		path := app.RequestURL(r, forwardedHeadersTrusted(r))
		check, err := guard.Evaluate(r.Context(), ip, path, r.UserAgent())
		if err != nil {
			log.Printf("ip guard: evaluate %s failed: %v", ip, err)
		}
		if check.Entry != nil && check.Pending && check.Entry.Decision == domain.IPGuardPending {
			log.Printf("ip guard: %s from %s path=%s mode=%s", check.Reason, ip, path, guard.CurrentMode())
		}
		if !check.Allowed {
			code := "ip_blocked"
			msg := fmt.Sprintf("ip %s is blocked by the ip guard", ip)
			if check.Pending {
				code = "ip_not_allowed"
				msg = fmt.Sprintf("ip %s is not whitelisted yet. New ips are sent to the owner's telegram for review; from a trusted ip allow it in Settings > Security.", ip)
			}
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error": map[string]string{"code": code, "message": msg},
			})
			guard.RecordOutcome(r.Context(), ip, http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), ipGuardContextKey{}, ip)
		// Capture the outcome (success vs failed) for the list; entries are
		// created on any call, successful or not (see IPGuard.Evaluate).
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r.WithContext(ctx))
		guard.RecordOutcome(r.Context(), ip, ww.Status())
	})
}

// --- Settings → Security handlers (session required) ---

func (s *Server) getIPGuardSettings(w http.ResponseWriter, r *http.Request) {
	status, err := s.svc.IPGuardStatus(r.Context(), clientIP(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// updateIPGuardSettings saves UI overrides (mode / trusted proxies) and
// applies them immediately. Body: {"mode": "monitor"|"enforce"|"off"|"",
// "trusted_proxies": ["10.0.0.0/8"], "reset": false}. mode:"" or
// reset:true clears UI overrides back to the environment values.
func (s *Server) updateIPGuardSettings(w http.ResponseWriter, r *http.Request) {
	var body app.IPGuardSettingsUpdate
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	if !body.Reset && body.Mode == nil && body.AlertDest == nil && body.AlertChatID == nil && body.AlertBotToken == nil && body.AlertBotChatID == nil && body.AlertBotAPIURL == nil && body.TrustedProxies == nil {
		writeErr(w, fmt.Errorf("%w: nothing to save", domain.ErrValidation))
		return
	}
	if _, err := s.svc.UpdateIPGuardSettings(r.Context(), body); err != nil {
		writeErr(w, err)
		return
	}
	status, err := s.svc.IPGuardStatus(r.Context(), clientIP(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) createIPGuardEntry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Address  string `json:"address"`
		Decision string `json:"decision"`
		Label    string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, domain.ErrValidation)
		return
	}
	entry, err := s.svc.CreateIPGuardEntry(r.Context(), body.Address, domain.IPGuardDecision(body.Decision), body.Label)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (s *Server) patchIPGuardEntry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Decision *string `json:"decision"`
		Label    *string `json:"label"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Decision == nil && body.Label == nil) {
		writeErr(w, fmt.Errorf("%w: expected {\"decision\": \"allow\"|\"block\"} and/or {\"label\": \"...\"}", domain.ErrValidation))
		return
	}
	id := chi.URLParam(r, "id")
	if s.svc.IPGuard == nil || s.svc.IPGuard.Repo == nil {
		writeErr(w, domain.ErrNotConfigured)
		return
	}
	current, err := s.svc.IPGuard.Repo.GetIPGuardEntry(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	decision := current.Decision
	if body.Decision != nil {
		decision = domain.IPGuardDecision(*body.Decision)
	}
	label := current.Label
	keepLabel := body.Label == nil
	if body.Label != nil {
		label = *body.Label
	}
	entry, err := s.svc.SetIPGuardDecision(r.Context(), id, decision, label, keepLabel)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) deleteIPGuardEntry(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteIPGuardEntry(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) allowCurrentIPGuard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label string `json:"label"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	entry, err := s.svc.AllowCurrentIP(r.Context(), clientIP(r), body.Label)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (s *Server) testIPGuardAlert(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.SendIPGuardTestAlert(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	channel := ""
	if s.svc.IPGuard != nil {
		channel = s.svc.IPGuard.CurrentAlertChannelLabel()
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent", "channel": channel})
}
