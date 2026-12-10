package app

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vrc/nimbus/internal/domain"
)

// IPGuardMode controls how unknown client IPs are treated.
//
//   - off:     feature disabled; nothing is tracked or blocked.
//   - monitor: new IPs are recorded as pending and reported to the owner
//     over Telegram, but requests keep flowing ("keep normal"). IPs the
//     owner explicitly blocks are rejected. This is the default: the
//     whitelist is learned by review, never by lockout.
//   - enforce: only whitelisted IPs (plus loopback and the static env
//     allowlist) may use the API. New IPs are still reported over Telegram
//     so the owner can allow them from a trusted IP or the server shell.
type IPGuardMode string

const (
	IPGuardOff     IPGuardMode = "off"
	IPGuardMonitor IPGuardMode = "monitor"
	IPGuardEnforce IPGuardMode = "enforce"
)

const (
	ipGuardCacheTTL   = 30 * time.Second
	ipGuardAlertLimit = 30 // max Telegram alerts per rolling hour
	ipGuardRetryAfter = time.Hour
)

// IPGuard evaluates client IPs against the whitelist/blacklist and sends
// one Telegram alert per newly seen IP.
type IPGuard struct {
	Repo          domain.IPGuardRepository
	Mode          IPGuardMode
	AllowStatic   []string // normalized IPs/CIDRs from NIMBUS_IP_ALLOWLIST
	BlockStatic   []string // normalized IPs/CIDRs from NIMBUS_IP_BLOCKLIST
	Notify        func(ctx context.Context, text string) error
	NotifyChannel string // human-readable channel name for status/docs
	// TrustedProxies are the only peers whose X-Forwarded-For / X-Real-IP
	// headers are believed (NIMBUS_TRUSTED_PROXIES). Nil means defaults.
	TrustedProxies []netip.Prefix

	mu            sync.Mutex
	cache         map[string]ipGuardCacheEntry
	alertTimes    []time.Time
	alertAttempts map[string]time.Time
	async         bool
	now           func() time.Time
}

type ipGuardCacheEntry struct {
	decision domain.IPGuardDecision
	blocked  bool
	pending  bool
	allowed  bool
	entryID  string
	expires  time.Time
}

// IPCheck is the verdict for one request.
type IPCheck struct {
	IP      string               `json:"ip"`
	Mode    IPGuardMode          `json:"mode"`
	Allowed bool                 `json:"allowed"`
	Blocked bool                 `json:"blocked"`
	Pending bool                 `json:"pending"`
	Known   bool                 `json:"known"`
	Entry   *domain.IPGuardEntry `json:"entry,omitempty"`
	Reason  string               `json:"reason"`
}

func NewIPGuard(repo domain.IPGuardRepository, mode IPGuardMode, allowStatic, blockStatic []string, notify func(ctx context.Context, text string) error, notifyChannel string, trustedProxies []string) *IPGuard {
	switch mode {
	case IPGuardOff, IPGuardMonitor, IPGuardEnforce:
	default:
		mode = IPGuardMonitor
	}
	g := &IPGuard{
		Repo:          repo,
		Mode:          mode,
		Notify:        notify,
		NotifyChannel: notifyChannel,
		cache:         map[string]ipGuardCacheEntry{},
		alertAttempts: map[string]time.Time{},
		async:         true,
		now:           time.Now,
	}
	for _, s := range allowStatic {
		if normalized, err := domain.NormalizeIPNetwork(s); err == nil {
			g.AllowStatic = append(g.AllowStatic, normalized)
		}
	}
	for _, s := range blockStatic {
		if normalized, err := domain.NormalizeIPNetwork(s); err == nil {
			g.BlockStatic = append(g.BlockStatic, normalized)
		}
	}
	g.TrustedProxies = ParseTrustedProxies(trustedProxies)
	return g
}

func (g *IPGuard) Enabled() bool { return g != nil && g.Mode != IPGuardOff && g.Mode != "" }

// --- trusted proxies / real client IP ---

// DefaultTrustedProxyPrefixes are trusted when NIMBUS_TRUSTED_PROXIES is
// unset: loopback plus private/link-local ranges. That covers a reverse
// proxy on the same host or Docker network (e.g. Caddy) while a direct
// internet client can never spoof its address with forwarding headers.
var defaultTrustedProxyPrefixes = ParseTrustedProxies([]string{
	"127.0.0.0/8", "::1/128",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	"100.64.0.0/10", // CGNAT / some container & tunnel networks
	"169.254.0.0/16", "fe80::/10",
})

func DefaultTrustedProxyPrefixes() []netip.Prefix {
	return defaultTrustedProxyPrefixes
}

// ParseTrustedProxies parses IP/CIDR strings, silently dropping invalid
// ones (config.Load validates upstream and reports typos first).
func ParseTrustedProxies(raw []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		if prefix, err := domain.IPPrefix(s); err == nil {
			out = append(out, prefix.Masked())
		}
	}
	return out
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func remoteAddrIP(remoteAddr string) (netip.Addr, string, bool) {
	host := remoteAddr
	if h, port, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
		_ = port
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, host, false
	}
	return addr.Unmap(), host, true
}

// ResolveClientIP returns the canonical client IP for a request. Forwarding
// headers are honored only when the direct peer is a trusted proxy: the
// X-Forwarded-For chain is walked right-to-left skipping trusted proxies,
// and the first untrusted address is the client. When every hop is trusted
// the leftmost address wins. Direct (untrusted) peers cannot spoof headers.
func ResolveClientIP(r *http.Request, trusted []netip.Prefix) string {
	remote, _, ok := remoteAddrIP(r.RemoteAddr)
	if !ok {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if len(trusted) == 0 {
		trusted = DefaultTrustedProxyPrefixes()
	}
	if !isTrustedProxy(remote, trusted) {
		return remote.String()
	}
	var chain []netip.Addr
	for _, part := range strings.Split(r.Header.Get("X-Forwarded-For"), ",") {
		if addr, err := netip.ParseAddr(strings.TrimSpace(part)); err == nil {
			chain = append(chain, addr.Unmap())
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if !isTrustedProxy(chain[i], trusted) {
			return chain[i].String()
		}
	}
	if len(chain) > 0 {
		return chain[0].String()
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
		return addr.Unmap().String()
	}
	return remote.String()
}

// --- evaluation ---

func (g *IPGuard) staticDecision(addr netip.Addr) (domain.IPGuardDecision, bool) {
	for _, network := range g.BlockStatic {
		if domain.IPInNetwork(addr, network) {
			return domain.IPGuardBlock, true
		}
	}
	for _, network := range g.AllowStatic {
		if domain.IPInNetwork(addr, network) {
			return domain.IPGuardAllow, true
		}
	}
	return "", false
}

// Evaluate records a sighting (unknown IPs become pending entries), applies
// the mode, and fires a Telegram alert for new pending IPs. Repo failures
// fail open in monitor mode and closed in enforce mode; the returned error
// is for logging only.
func (g *IPGuard) Evaluate(ctx context.Context, ipStr, path, userAgent string) (IPCheck, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		// Unparseable peer (e.g. a unix socket): never track or block it.
		return IPCheck{IP: ipStr, Mode: g.Mode, Allowed: true, Known: true, Reason: "unparseable peer"}, nil
	}
	addr = addr.Unmap()
	check := IPCheck{IP: addr.String(), Mode: g.Mode}
	if addr.IsLoopback() {
		check.Allowed, check.Known, check.Reason = true, true, "loopback"
		return check, nil
	}
	if decision, ok := g.staticDecision(addr); ok {
		check.Known = true
		if decision == domain.IPGuardBlock {
			check.Blocked, check.Reason = true, "blocked by NIMBUS_IP_BLOCKLIST"
			return check, nil
		}
		check.Allowed, check.Reason = true, "allowed by NIMBUS_IP_ALLOWLIST"
		return check, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := g.now()
	if cached, ok := g.cached(addr.String(), now); ok {
		check.Allowed, check.Blocked, check.Pending, check.Known = cached.allowed, cached.blocked, cached.pending, true
		check.Reason = "cached " + string(cached.decision)
		return check, nil
	}
	if g.Repo == nil {
		check.Allowed = g.Mode != IPGuardEnforce
		check.Pending = !check.Allowed
		check.Reason = "no ip guard repository"
		return check, fmt.Errorf("ip guard repository is nil")
	}
	entries, err := g.Repo.ListIPGuardEntries(ctx)
	if err != nil {
		check.Allowed = g.Mode != IPGuardEnforce
		check.Pending = !check.Allowed
		check.Reason = "lookup failed"
		return check, err
	}
	// Exact entry wins; otherwise the longest-prefix CIDR entry covers it.
	var exact *domain.IPGuardEntry
	var cover *domain.IPGuardEntry
	bestBits := -1
	for i := range entries {
		e := &entries[i]
		if e.Address == addr.String() {
			entry := entries[i]
			exact = &entry
			break
		}
		if prefix, err := domain.IPPrefix(e.Address); err == nil && prefix.Contains(addr) && prefix.Bits() > bestBits {
			bestBits = prefix.Bits()
			entry := entries[i]
			cover = &entry
		}
	}
	matched := exact
	if matched == nil {
		matched = cover
	}
	if matched != nil {
		if exact != nil {
			recorded, _, recErr := g.Repo.RecordIPSeen(ctx, domain.IPGuardEntry{
				Address: addr.String(), LastSeenAt: now, LastPath: path, LastUserAgent: userAgent,
			})
			if recErr != nil {
				check.Allowed = g.Mode != IPGuardEnforce
				check.Reason = "record failed"
				return check, recErr
			}
			matched = &recorded
		}
		check.Entry = matched
		check.Known = true
		applyDecision(&check, matched.Decision, g.Mode)
		g.storeCache(addr.String(), check, now)
		if matched.Decision == domain.IPGuardPending && matched.NotifiedAt == nil {
			g.maybeNotify(*matched)
		}
		return check, nil
	}
	// Brand-new IP: record as pending and alert the owner once.
	recorded, created, recErr := g.Repo.RecordIPSeen(ctx, domain.IPGuardEntry{
		Address: addr.String(), Decision: domain.IPGuardPending, Label: "Auto-detected",
		FirstSeenAt: now, LastSeenAt: now, LastPath: path, LastUserAgent: userAgent,
	})
	if recErr != nil {
		check.Allowed = g.Mode != IPGuardEnforce
		check.Pending = !check.Allowed
		check.Reason = "record failed"
		return check, recErr
	}
	check.Entry = &recorded
	check.Known = !created
	applyDecision(&check, domain.IPGuardPending, g.Mode)
	g.storeCache(addr.String(), check, now)
	if recorded.NotifiedAt == nil {
		g.maybeNotify(recorded)
	}
	return check, nil
}

func applyDecision(check *IPCheck, decision domain.IPGuardDecision, mode IPGuardMode) {
	switch decision {
	case domain.IPGuardBlock:
		check.Allowed, check.Blocked, check.Pending = false, true, false
		check.Reason = "blocked by ip guard"
	case domain.IPGuardAllow:
		check.Allowed, check.Blocked, check.Pending = true, false, false
		check.Reason = "whitelisted"
	default: // pending
		check.Pending = true
		check.Blocked = false
		check.Allowed = mode != IPGuardEnforce
		if check.Allowed {
			check.Reason = "new ip (monitor mode)"
		} else {
			check.Reason = "ip not whitelisted (enforce mode)"
		}
	}
}

func (g *IPGuard) cached(ip string, now time.Time) (ipGuardCacheEntry, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.cache[ip]
	if !ok || now.After(entry.expires) {
		return ipGuardCacheEntry{}, false
	}
	return entry, true
}

func (g *IPGuard) storeCache(ip string, check IPCheck, now time.Time) {
	decision := domain.IPGuardPending
	if check.Blocked {
		decision = domain.IPGuardBlock
	} else if check.Allowed && !check.Pending {
		decision = domain.IPGuardAllow
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cache == nil {
		g.cache = map[string]ipGuardCacheEntry{}
	}
	g.cache[ip] = ipGuardCacheEntry{
		decision: decision, blocked: check.Blocked, pending: check.Pending, allowed: check.Allowed,
		entryID: entryID(check.Entry), expires: now.Add(ipGuardCacheTTL),
	}
}

func entryID(e *domain.IPGuardEntry) string {
	if e == nil {
		return ""
	}
	return e.ID
}

// Invalidate drops cached verdicts after an allow/block/delete change.
func (g *IPGuard) Invalidate() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.cache = map[string]ipGuardCacheEntry{}
}

// maybeNotify sends the new-IP Telegram alert at most once per hour per IP
// (and at most ipGuardAlertLimit alerts per rolling hour overall), then
// marks the entry notified so later sightings stay quiet.
func (g *IPGuard) maybeNotify(entry domain.IPGuardEntry) {
	if g.Notify == nil {
		return
	}
	now := g.now()
	g.mu.Lock()
	if last, ok := g.alertAttempts[entry.Address]; ok && now.Sub(last) < ipGuardRetryAfter {
		g.mu.Unlock()
		return
	}
	// Prune the rolling-hour window.
	cutoff := now.Add(-time.Hour)
	kept := g.alertTimes[:0]
	for _, t := range g.alertTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	g.alertTimes = kept
	if len(g.alertTimes) >= ipGuardAlertLimit {
		g.mu.Unlock()
		log.Printf("ip guard: alert budget reached; new ip %s recorded without telegram alert", entry.Address)
		return
	}
	g.alertTimes = append(g.alertTimes, now)
	if g.alertAttempts == nil {
		g.alertAttempts = map[string]time.Time{}
	}
	g.alertAttempts[entry.Address] = now
	g.mu.Unlock()

	text := FormatIPGuardAlert(entry, g.Mode)
	send := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := g.Notify(ctx, text); err != nil {
			log.Printf("ip guard: telegram alert for %s failed: %v", entry.Address, err)
			return
		}
		if g.Repo != nil {
			if err := g.Repo.MarkIPGuardNotified(ctx, entry.ID, g.now()); err != nil {
				log.Printf("ip guard: marking %s notified failed: %v", entry.Address, err)
			}
		}
		log.Printf("ip guard: new ip %s reported to telegram (mode %s)", entry.Address, g.Mode)
	}
	if g.async {
		go send()
	} else {
		send()
	}
}

// FormatIPGuardAlert builds the Telegram message for a new IP.
func FormatIPGuardAlert(entry domain.IPGuardEntry, mode IPGuardMode) string {
	verdict := "allowed for now (monitor mode)"
	if mode == IPGuardEnforce {
		verdict = "BLOCKED until you allow it (enforce mode)"
	}
	var b strings.Builder
	b.WriteString("🛡️ Nimbus IP Guard — new IP seen\n\n")
	fmt.Fprintf(&b, "IP: %s\n", entry.Address)
	fmt.Fprintf(&b, "Status: %s\n", verdict)
	if !entry.FirstSeenAt.IsZero() {
		fmt.Fprintf(&b, "First seen: %s UTC\n", entry.FirstSeenAt.UTC().Format("2006-01-02 15:04:05"))
	}
	if entry.LastPath != "" {
		fmt.Fprintf(&b, "Path: %s\n", entry.LastPath)
	}
	if entry.LastUserAgent != "" {
		fmt.Fprintf(&b, "User-Agent: %s\n", entry.LastUserAgent)
	}
	fmt.Fprintf(&b, "Requests so far: %d\n\n", entry.RequestCount)
	b.WriteString("If this is you: open Nimbus → Settings → Security → Allow (keep normal).\n")
	b.WriteString("If this is not you: open Nimbus → Settings → Security → Block.")
	return b.String()
}

// NotifyNow sends a message immediately (Settings “Send test alert”).
func (g *IPGuard) NotifyNow(ctx context.Context, text string) error {
	if g == nil || g.Notify == nil {
		return fmt.Errorf("%w: telegram alert is not configured", domain.ErrNotConfigured)
	}
	return g.Notify(ctx, text)
}

// --- management API used by Settings → Security ---

type IPGuardStatus struct {
	Mode            IPGuardMode           `json:"mode"`
	AlertConfigured bool                  `json:"alert_configured"`
	AlertChannel    string                `json:"alert_channel,omitempty"`
	CurrentIP       string                `json:"current_ip,omitempty"`
	EnvAllow        []string              `json:"env_allow"`
	EnvBlock        []string              `json:"env_block"`
	TrustedProxies  []string              `json:"trusted_proxies,omitempty"`
	PendingCount    int                   `json:"pending_count"`
	Entries         []domain.IPGuardEntry `json:"entries"`
}

func (s *Services) IPGuardStatus(ctx context.Context, currentIP string) (IPGuardStatus, error) {
	status := IPGuardStatus{EnvAllow: []string{}, EnvBlock: []string{}, Entries: []domain.IPGuardEntry{}}
	g := s.IPGuard
	if g == nil {
		status.Mode = IPGuardOff
		status.CurrentIP = currentIP
		return status, nil
	}
	status.Mode = g.Mode
	status.AlertConfigured = g.Notify != nil
	status.AlertChannel = g.NotifyChannel
	status.CurrentIP = currentIP
	status.EnvAllow = append(status.EnvAllow, g.AllowStatic...)
	status.EnvBlock = append(status.EnvBlock, g.BlockStatic...)
	trusted := g.TrustedProxies
	if len(trusted) == 0 {
		trusted = DefaultTrustedProxyPrefixes()
	}
	for _, prefix := range trusted {
		status.TrustedProxies = append(status.TrustedProxies, prefix.String())
	}
	if g.Repo == nil {
		return status, nil
	}
	entries, err := g.Repo.ListIPGuardEntries(ctx)
	if err != nil {
		return status, err
	}
	status.Entries = entries
	for _, e := range entries {
		if e.Decision == domain.IPGuardPending {
			status.PendingCount++
		}
	}
	return status, nil
}

func (s *Services) ListIPGuardEntries(ctx context.Context) ([]domain.IPGuardEntry, error) {
	if s.IPGuard == nil || s.IPGuard.Repo == nil {
		return []domain.IPGuardEntry{}, nil
	}
	return s.IPGuard.Repo.ListIPGuardEntries(ctx)
}

func validateGuardDecision(decision domain.IPGuardDecision) error {
	if decision != domain.IPGuardAllow && decision != domain.IPGuardBlock {
		return fmt.Errorf("%w: decision must be \"allow\" or \"block\"", domain.ErrValidation)
	}
	return nil
}

func (s *Services) CreateIPGuardEntry(ctx context.Context, address string, decision domain.IPGuardDecision, label string) (domain.IPGuardEntry, error) {
	if s.IPGuard == nil || s.IPGuard.Repo == nil {
		return domain.IPGuardEntry{}, fmt.Errorf("%w: ip guard is not configured", domain.ErrNotConfigured)
	}
	if err := validateGuardDecision(decision); err != nil {
		return domain.IPGuardEntry{}, err
	}
	normalized, err := domain.NormalizeIPNetwork(address)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	entry, err := s.IPGuard.Repo.UpsertIPGuardEntry(ctx, domain.IPGuardEntry{
		Address: normalized, Decision: decision, Label: strings.TrimSpace(label),
	})
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	s.IPGuard.Invalidate()
	return entry, nil
}

func (s *Services) SetIPGuardDecision(ctx context.Context, id string, decision domain.IPGuardDecision, label string, keepLabel bool) (domain.IPGuardEntry, error) {
	if s.IPGuard == nil || s.IPGuard.Repo == nil {
		return domain.IPGuardEntry{}, fmt.Errorf("%w: ip guard is not configured", domain.ErrNotConfigured)
	}
	if err := validateGuardDecision(decision); err != nil {
		return domain.IPGuardEntry{}, err
	}
	current, err := s.IPGuard.Repo.GetIPGuardEntry(ctx, id)
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	if keepLabel {
		label = current.Label
	}
	entry, err := s.IPGuard.Repo.UpdateIPGuardEntry(ctx, id, decision, strings.TrimSpace(label))
	if err != nil {
		return domain.IPGuardEntry{}, err
	}
	s.IPGuard.Invalidate()
	return entry, nil
}

func (s *Services) DeleteIPGuardEntry(ctx context.Context, id string) error {
	if s.IPGuard == nil || s.IPGuard.Repo == nil {
		return fmt.Errorf("%w: ip guard is not configured", domain.ErrNotConfigured)
	}
	if err := s.IPGuard.Repo.DeleteIPGuardEntry(ctx, id); err != nil {
		return err
	}
	s.IPGuard.Invalidate()
	return nil
}

// AllowCurrentIP whitelists the caller's own IP in one tap (Settings →
// Security). Loopback is always allowed and needs no entry.
func (s *Services) AllowCurrentIP(ctx context.Context, ip string, label string) (domain.IPGuardEntry, error) {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return domain.IPGuardEntry{}, fmt.Errorf("%w: could not determine your ip", domain.ErrValidation)
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return domain.IPGuardEntry{}, fmt.Errorf("%w: loopback is always allowed", domain.ErrValidation)
	}
	if strings.TrimSpace(label) == "" {
		label = "My current IP"
	}
	return s.CreateIPGuardEntry(ctx, addr.String(), domain.IPGuardAllow, label)
}

func (s *Services) SendIPGuardTestAlert(ctx context.Context) error {
	if s.IPGuard == nil {
		return fmt.Errorf("%w: ip guard is disabled", domain.ErrNotConfigured)
	}
	text := "🛡️ Nimbus IP Guard test alert\n\n" +
		"If you can read this, new-IP alerts will reach your Telegram.\n" +
		"Mode and whitelist settings live in Settings → Security."
	return s.IPGuard.NotifyNow(ctx, text)
}

// SortedIPGuardEntries is a small helper for deterministic listing in tests/UI.
func SortedIPGuardEntries(entries []domain.IPGuardEntry) []domain.IPGuardEntry {
	out := append([]domain.IPGuardEntry(nil), entries...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Decision != out[j].Decision {
			return out[i].Decision == domain.IPGuardPending
		}
		return out[i].LastSeenAt.After(out[j].LastSeenAt)
	})
	return out
}
