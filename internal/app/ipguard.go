package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	// ipGuardLoginAlertThrottle dedupes login alerts per client IP: one
	// interactive sign-in mints tokens more than once in quick succession
	// (passkey/TOTP unlock, then session resume; the web app even probes
	// /auth/resume to validate the access key before resuming for real),
	// so only the first success within this window is reported.
	ipGuardLoginAlertThrottle = 5 * time.Minute
)

// IPGuard evaluates client IPs against the whitelist/blacklist and sends
// one Telegram alert per newly seen IP. Mode and trusted proxies can be
// overridden live from Settings → Security (persisted in the DB); the
// constructor values from the environment are the fallback ("environment"
// source). Concurrent access is safe.
type IPGuard struct {
	Repo          domain.IPGuardRepository
	AllowStatic   []string // normalized IPs/CIDRs from NIMBUS_IP_ALLOWLIST
	BlockStatic   []string // normalized IPs/CIDRs from NIMBUS_IP_BLOCKLIST
	Notify        func(ctx context.Context, text string) error
	NotifyChannel string // human-readable channel name for status/docs
	// GeoLookup resolves a public IP to location/ASN (ip2geo databases).
	// Nil disables enrichment; lookups are local and fast.
	GeoLookup func(ctx context.Context, ip string) (domain.IPGeoInfo, bool)
	GeoReady  func() bool
	mu        sync.Mutex
	// runtime publishes the request-hot settings (mode and trusted proxies)
	// as an immutable snapshot so per-request checks do not contend on mu.
	runtime    atomic.Pointer[ipGuardRuntime]
	cacheMu    sync.RWMutex
	outcomeMu  sync.Mutex
	mode       IPGuardMode
	envMode    IPGuardMode
	modeFromUI bool
	// Alert destination (UI override wins over envAlertDest).
	alertDest       string
	envAlertDest    string
	alertDestFromUI bool
	alertChatID     int64 // effective custom-destination chat ID (UI-saved)
	// Bot config: env is the fallback seed (SetEnvBotConfig), UI-saved
	// values (token encrypted at rest) override when present.
	botToken, botChatID, botAPIURL          string
	envBotToken, envBotChatID, envBotAPIURL string
	botFromUI                               bool
	// trustedProxies are the only peers whose X-Forwarded-For / X-Real-IP
	// headers are believed. Nil means "unset" (environment/defaults apply
	// at resolution time); a non-nil empty slice means trust nobody.
	trustedProxies []netip.Prefix
	envProxies     []string // normalized env list (empty = defaults)
	trustedFromUI  bool
	cache          map[string]ipGuardCacheEntry
	cacheGen       uint64
	alertTimes     []time.Time
	alertAttempts  map[string]time.Time
	loginAlerts    map[string]time.Time // last login-success alert per IP
	outcomes       map[string]ipOutcomeState
	failures       map[string]*ipFailureState
	async          bool
	now            func() time.Time
	wg             sync.WaitGroup
}

type ipGuardRuntime struct {
	mode           IPGuardMode
	trustedProxies []netip.Prefix
}

type ipOutcomeState struct {
	status int
	at     time.Time
}

const ipOutcomeThrottle = 30 * time.Second

// Repeated-failure alerting: at/after this many failed responses from one
// IP within the window, Telegram gets one alert (then at most hourly).
const (
	ipGuardFailureThreshold = 10
	ipGuardFailureWindow    = time.Hour
)

type ipFailureState struct {
	count     int
	window    time.Time
	lastAlert time.Time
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

// Alert destinations for Telegram alerts (Settings → Security).
const (
	IPAlertDestStorage = "storage" // Nimbus Storage channel/group (default)
	IPAlertDestSaved   = "saved"   // Saved Messages of the signed-in account
	IPAlertDestBot     = "bot"     // configured alert bot chat
	IPAlertDestCustom  = "custom"  // any group/channel/user by chat ID
)

func validAlertDest(s string) bool {
	switch s {
	case IPAlertDestStorage, IPAlertDestSaved, IPAlertDestBot, IPAlertDestCustom:
		return true
	}
	return false
}

// NewIPGuard builds the guard. The optional alertDest is the environment
// fallback destination ("storage" by default in main); UI-saved settings
// override it via ApplyPersistedSettings.
func NewIPGuard(repo domain.IPGuardRepository, mode IPGuardMode, allowStatic, blockStatic []string, notify func(ctx context.Context, text string) error, notifyChannel string, trustedProxies []string, alertDest ...string) *IPGuard {
	switch mode {
	case IPGuardOff, IPGuardMonitor, IPGuardEnforce:
	default:
		mode = IPGuardMonitor
	}
	envDest := IPAlertDestSaved
	if len(alertDest) > 0 && validAlertDest(alertDest[0]) {
		envDest = alertDest[0]
	}
	g := &IPGuard{
		Repo:          repo,
		mode:          mode,
		envMode:       mode,
		alertDest:     envDest,
		envAlertDest:  envDest,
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
	for _, s := range trustedProxies {
		if normalized, err := domain.NormalizeIPNetwork(s); err == nil {
			g.envProxies = append(g.envProxies, normalized)
		}
	}
	if len(g.envProxies) > 0 {
		g.trustedProxies = ParseTrustedProxies(g.envProxies)
	}
	g.runtime.Store(&ipGuardRuntime{mode: g.mode, trustedProxies: g.trustedProxies})
	return g
}

// CurrentMode returns the effective mode (UI override if saved, else env).
func (g *IPGuard) CurrentMode() IPGuardMode {
	if g == nil {
		return IPGuardOff
	}
	if rt := g.runtime.Load(); rt != nil {
		return rt.mode
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.mode
}

// CurrentAlertDest returns the effective alert destination
// ("storage"|"saved"|"bot"|"custom", UI override if saved, else env).
func (g *IPGuard) CurrentAlertDest() string {
	if g == nil {
		return IPAlertDestStorage
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.alertDest
}

// CurrentAlertChatID returns the effective custom-destination chat ID.
func (g *IPGuard) CurrentAlertChatID() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.alertChatID
}

// CurrentAlertChannelLabel returns the human-readable label for the
// currently selected alert destination.
func (g *IPGuard) CurrentAlertChannelLabel() string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return alertChannelLabel(g.alertDest, g.alertChatID, g.botConfiguredLocked(), g.NotifyChannel)
}

// SetEnvBotConfig seeds the environment bot fallback (called once by main
// before persisted UI settings are applied).
func (g *IPGuard) SetEnvBotConfig(token, chatID, apiURL string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.envBotToken = strings.TrimSpace(token)
	g.envBotChatID = strings.TrimSpace(chatID)
	g.envBotAPIURL = strings.TrimRight(strings.TrimSpace(apiURL), "/")
	if !g.botFromUI {
		g.botToken = g.envBotToken
		g.botChatID = g.envBotChatID
		g.botAPIURL = g.envBotAPIURL
	}
}

// CurrentBotConfig returns the effective bot credentials. Configured means
// both token and chat ID are present.
func (g *IPGuard) CurrentBotConfig() (token, chatID, apiURL string, configured bool) {
	if g == nil {
		return "", "", "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.botToken, g.botChatID, g.botAPIURL, g.botToken != "" && g.botChatID != ""
}

func (g *IPGuard) botConfiguredLocked() bool {
	return g.botToken != "" && g.botChatID != ""
}

// CurrentTrustedProxies returns the effective trusted-proxy prefixes.
// Nil means unset (defaults apply); empty means trust nobody. Callers must
// not mutate the returned slice.
func (g *IPGuard) CurrentTrustedProxies() []netip.Prefix {
	if g == nil {
		return nil
	}
	if rt := g.runtime.Load(); rt != nil {
		return rt.trustedProxies
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.trustedProxies
}

func (g *IPGuard) Enabled() bool {
	if g == nil {
		return false
	}
	mode := g.CurrentMode()
	return mode != IPGuardOff && mode != ""
}

// ApplyPersistedSettings applies UI-saved settings over the environment
// defaults. Empty mode / TrustedSet=false fall back to the env values.
func (g *IPGuard) ApplyPersistedSettings(settings domain.IPGuardSettings) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if settings.Mode != "" {
		switch IPGuardMode(settings.Mode) {
		case IPGuardOff, IPGuardMonitor, IPGuardEnforce:
			g.mode = IPGuardMode(settings.Mode)
			g.modeFromUI = true
		}
	} else {
		g.mode = g.envMode
		g.modeFromUI = false
	}
	if validAlertDest(settings.AlertDest) {
		g.alertDest = settings.AlertDest
		g.alertDestFromUI = true
		g.alertChatID = settings.AlertChatID
	} else {
		g.alertDest = g.envAlertDest
		g.alertDestFromUI = false
		g.alertChatID = 0
	}
	// Bot config: any persisted UI bot field overrides the env seed.
	if settings.AlertBotToken != "" || settings.AlertBotChatID != "" || settings.AlertBotAPIURL != "" {
		g.botToken = settings.AlertBotToken
		if g.botToken == "" {
			g.botToken = g.envBotToken
		}
		g.botChatID = settings.AlertBotChatID
		if g.botChatID == "" {
			g.botChatID = g.envBotChatID
		}
		g.botAPIURL = settings.AlertBotAPIURL
		if g.botAPIURL == "" {
			g.botAPIURL = g.envBotAPIURL
		}
		g.botFromUI = true
	} else {
		g.botToken = g.envBotToken
		g.botChatID = g.envBotChatID
		g.botAPIURL = g.envBotAPIURL
		g.botFromUI = false
	}
	if settings.TrustedSet {
		g.trustedProxies = ParseTrustedProxies(settings.TrustedProxies) // non-nil even when empty
		g.trustedFromUI = true
	} else {
		g.trustedFromUI = false
		if len(g.envProxies) > 0 {
			g.trustedProxies = ParseTrustedProxies(g.envProxies)
		} else {
			g.trustedProxies = nil
		}
	}
	g.runtime.Store(&ipGuardRuntime{mode: g.mode, trustedProxies: g.trustedProxies})
	g.mu.Unlock()
	g.Invalidate()
}

// --- trusted proxies / real client IP ---

// cloudflarePrefixes are Cloudflare's published edge ranges
// (https://www.cloudflare.com/ips/). They are part of the default trusted
// proxies, and hops in these ranges are also always skipped during the
// forwarded-for walk behind an already-trusted peer (isTrustedHop) —
// otherwise traffic arriving via Cloudflare (172.64.0.0/13 etc.) in front of
// a Coolify/Caddy private proxy resolves to the edge IP instead of the real
// client, even when the configured list is just 172.16.0.0/12. Remove them
// from the defaults by saving an explicit list in Settings → Security if
// you do not front this server with Cloudflare.
var cloudflarePrefixes = ParseTrustedProxies([]string{
	"103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"104.16.0.0/13", "104.24.0.0/14", "108.162.192.0/18",
	"131.0.72.0/22", "141.101.64.0/18", "162.158.0.0/15",
	"172.64.0.0/13", "173.245.48.0/20", "188.114.96.0/20",
	"190.93.240.0/20", "197.234.240.0/22", "198.41.128.0/17",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32",
	"2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
})

func isCloudflareIP(addr netip.Addr) bool {
	return isTrustedProxy(addr, cloudflarePrefixes)
}

// DefaultTrustedProxyPrefixes are trusted when NIMBUS_TRUSTED_PROXIES is
// unset: loopback plus private/link-local ranges (covers a reverse proxy
// on the same host or Docker network — Caddy, Coolify's proxy on its
// 172.x private network) plus Cloudflare's edge ranges. A direct internet
// client can never spoof its address with forwarding headers: untrusted
// peers are returned as-is, and the chain walk stops at the first
// untrusted hop.
var defaultTrustedProxyPrefixes = append(ParseTrustedProxies([]string{
	"127.0.0.0/8", "::1/128",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
	"100.64.0.0/10", // CGNAT / some container & tunnel networks
	"169.254.0.0/16", "fe80::/10",
	"fd00::/8", // IPv6 ULA — Docker networks (incl. Coolify proxies) use these
}), cloudflarePrefixes...)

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

// isTrustedHop reports whether a chain hop may be skipped during the walk:
// configured trusted proxies, plus Cloudflare edge IPs. Cloudflare hops are
// always skippable *behind* an already-trusted peer (see ResolveClientIP),
// so a narrow list like 172.16.0.0/12 (just the Coolify proxy network) still
// resolves Cloudflare → Coolify proxy → app traffic to the real client.
func isTrustedHop(addr netip.Addr, trusted []netip.Prefix) bool {
	return isTrustedProxy(addr, trusted) || isCloudflareIP(addr)
}

// ResolveClientIP returns the canonical client IP for a request. Forwarding
// headers are honored only when the direct peer is a trusted proxy: the
// X-Forwarded-For chain is walked right-to-left skipping trusted proxies
// (and Cloudflare edge hops, which sit in front of the trusted proxy in
// Cloudflare → reverse-proxy → app setups), and the first untrusted address
// is the client. When every hop is trusted the leftmost address wins.
// Direct (untrusted) peers cannot spoof headers — the peer check itself
// only honors the configured list. A nil trusted list means "unset" and
// falls back to the defaults; a non-nil empty list trusts nobody.
//
// Cloudflare: when the resolved address is still a Cloudflare edge IP (the
// chain ends at Cloudflare, e.g. a Tunnel) or no chain was supplied at all,
// CF-Connecting-IP — set by Cloudflare itself — is used instead. The walk
// result must actually be a Cloudflare address for this, so a client that
// connects directly cannot spoof the header past the recursive walk.
func ResolveClientIP(r *http.Request, trusted []netip.Prefix) string {
	remote, _, ok := remoteAddrIP(r.RemoteAddr)
	if !ok {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if trusted == nil {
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
	result := remote
	found := false
	for i := len(chain) - 1; i >= 0; i-- {
		if !isTrustedHop(chain[i], trusted) {
			result = chain[i]
			found = true
			break
		}
	}
	if !found && len(chain) > 0 {
		result = chain[0]
		found = true
	}
	if !found {
		if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			result = addr.Unmap()
			found = true
		}
	}
	if isCloudflareIP(result) || result == remote {
		if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
			if cf := addr.Unmap(); !isCloudflareIP(cf) {
				return cf.String()
			}
		}
	}
	return result.String()
}

// PeerIsTrusted reports whether remoteAddr is a trusted proxy peer. A nil
// trusted list means defaults (same convention as ResolveClientIP).
func PeerIsTrusted(remoteAddr string, trusted []netip.Prefix) bool {
	addr, _, ok := remoteAddrIP(remoteAddr)
	if !ok {
		return false
	}
	if trusted == nil {
		trusted = DefaultTrustedProxyPrefixes()
	}
	return isTrustedProxy(addr, trusted)
}

// RequestURL returns the absolute request URL shown in IP guard alerts:
// "METHOD scheme://host/path" with no query string. trustForwarded allows an
// X-Forwarded-Proto: https header to set the scheme (callers pass it only
// when the direct peer is a trusted proxy).
func RequestURL(r *http.Request, trustForwarded bool) string {
	if r == nil {
		return ""
	}
	scheme := "http"
	if r.TLS != nil || (trustForwarded && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "localhost"
	}
	path := ""
	if r.URL != nil {
		path = r.URL.EscapedPath()
	}
	if path == "" {
		path = "/"
	}
	method := strings.TrimSpace(r.Method)
	if method == "" {
		return scheme + "://" + host + path
	}
	return method + " " + scheme + "://" + host + path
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
	mode := g.CurrentMode()
	addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		// Unparseable peer (e.g. a unix socket): never track or block it.
		return IPCheck{IP: ipStr, Mode: mode, Allowed: true, Known: true, Reason: "unparseable peer"}, nil
	}
	addr = addr.Unmap()
	check := IPCheck{IP: addr.String(), Mode: mode}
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
		check.Allowed = mode != IPGuardEnforce
		check.Pending = !check.Allowed
		check.Reason = "no ip guard repository"
		return check, fmt.Errorf("ip guard repository is nil")
	}
	g.cacheMu.RLock()
	policyGen := g.cacheGen
	g.cacheMu.RUnlock()

	// Exact lookup first: the general list is capped (pending-first), so a
	// blocked row could be truncated out of it. Never decide policy from a
	// truncated list when the exact address is known.
	var exact *domain.IPGuardEntry
	if e, lookupErr := g.Repo.GetIPGuardByAddress(ctx, addr.String()); lookupErr == nil {
		entry := e
		exact = &entry
	}
	var cover *domain.IPGuardEntry
	if exact == nil {
		entries, listErr := g.Repo.ListIPGuardEntries(ctx)
		if listErr != nil {
			check.Allowed = mode != IPGuardEnforce
			check.Pending = !check.Allowed
			check.Reason = "lookup failed"
			return check, listErr
		}
		// Longest-prefix CIDR entry covers the address.
		bestBits := -1
		for i := range entries {
			e := &entries[i]
			if prefix, err := domain.IPPrefix(e.Address); err == nil && prefix.Contains(addr) && prefix.Bits() > bestBits {
				bestBits = prefix.Bits()
				entry := *e
				cover = &entry
			}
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
				check.Allowed = mode != IPGuardEnforce
				check.Reason = "record failed"
				return check, recErr
			}
			// Backfill geo/ASN once for entries predating the databases.
			if recorded.CountryCode == "" && recorded.ASN == "" {
				if info, ok := g.lookupGeo(ctx, addr); ok {
					_ = g.Repo.UpdateIPGuardGeo(ctx, recorded.ID, info)
					applyGeo(&recorded, info)
				}
			}
			matched = &recorded
		}
		check.Entry = matched
		check.Known = true
		applyDecision(&check, matched.Decision, mode)
		g.storeCacheIf(addr.String(), check, now, policyGen)
		if matched.Decision == domain.IPGuardPending && matched.NotifiedAt == nil {
			g.maybeNotify(*matched)
		}
		return check, nil
	}
	// Brand-new IP: record as pending and alert the owner once.
	newEntry := domain.IPGuardEntry{
		Address: addr.String(), Decision: domain.IPGuardPending, Label: "Auto-detected",
		FirstSeenAt: now, LastSeenAt: now, LastPath: path, LastUserAgent: userAgent,
	}
	if info, ok := g.lookupGeo(ctx, addr); ok {
		applyGeo(&newEntry, info)
	}
	recorded, created, recErr := g.Repo.RecordIPSeen(ctx, newEntry)
	if recErr != nil {
		check.Allowed = mode != IPGuardEnforce
		check.Pending = !check.Allowed
		check.Reason = "record failed"
		return check, recErr
	}
	check.Entry = &recorded
	check.Known = !created
	decision := recorded.Decision
	if created || decision == "" {
		decision = domain.IPGuardPending
	}
	applyDecision(&check, decision, mode)
	g.storeCacheIf(addr.String(), check, now, policyGen)
	if decision == domain.IPGuardPending && recorded.NotifiedAt == nil {
		g.maybeNotify(recorded)
	}
	return check, nil
}

// lookupGeo resolves a public IP via the configured provider, if any.
func (g *IPGuard) lookupGeo(ctx context.Context, addr netip.Addr) (domain.IPGeoInfo, bool) {
	if g == nil || g.GeoLookup == nil || !isPublicIPAddr(addr) {
		return domain.IPGeoInfo{}, false
	}
	return g.GeoLookup(ctx, addr.String())
}

func applyGeo(e *domain.IPGuardEntry, info domain.IPGeoInfo) {
	e.CountryCode = info.CountryCode
	e.CountryName = info.CountryName
	e.Region = info.Region
	e.City = info.City
	e.ASN = info.ASN
	e.ASNOrg = info.ASNOrg
}

// FormatGeoLocation renders "City, Region, Country" from whatever is known.
func FormatGeoLocation(info domain.IPGeoInfo) string {
	parts := []string{}
	for _, p := range []string{info.City, info.Region, info.CountryName} {
		if p = strings.TrimSpace(p); p != "" && (len(parts) == 0 || parts[len(parts)-1] != p) {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 && info.CountryCode != "" {
		return info.CountryCode
	}
	return strings.Join(parts, ", ")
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
	g.cacheMu.RLock()
	entry, ok := g.cache[ip]
	g.cacheMu.RUnlock()
	if !ok || now.After(entry.expires) {
		return ipGuardCacheEntry{}, false
	}
	return entry, true
}

func (g *IPGuard) storeCacheIf(ip string, check IPCheck, now time.Time, expectedGen uint64) {
	decision := domain.IPGuardPending
	if check.Blocked {
		decision = domain.IPGuardBlock
	} else if check.Allowed && !check.Pending {
		decision = domain.IPGuardAllow
	}
	g.cacheMu.Lock()
	if g.cache == nil {
		g.cache = map[string]ipGuardCacheEntry{}
	}
	if g.cacheGen != expectedGen {
		// Policy changed while we were evaluating; discard this verdict.
		g.cacheMu.Unlock()
		return
	}
	g.cache[ip] = ipGuardCacheEntry{
		decision: decision, blocked: check.Blocked, pending: check.Pending, allowed: check.Allowed,
		entryID: entryID(check.Entry), expires: now.Add(ipGuardCacheTTL),
	}
	g.cacheMu.Unlock()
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
	g.cacheMu.Lock()
	g.cache = map[string]ipGuardCacheEntry{}
	g.cacheGen++
	g.cacheMu.Unlock()
	g.outcomeMu.Lock()
	g.outcomes = map[string]ipOutcomeState{}
	g.outcomeMu.Unlock()
}

// RecordOutcome records a completed response status for an exact-IP entry
// (success <400 / failed >=400). Writes are throttled per IP: repeated
// identical statuses within ipOutcomeThrottle are sampled, a status change
// always writes. Missing entries (CIDR-covered, static, loopback) are a
// silent no-op. Independently of the DB sampling, every failed response is
// counted in memory; at ipGuardFailureThreshold failures within an hour a
// Telegram alert fires (see noteFailure), even though failed-only IPs do
// not appear in the successful-only list.
func (g *IPGuard) RecordOutcome(ctx context.Context, ip string, status int) {
	if g == nil || g.Repo == nil || status == 0 {
		return
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	now := g.now()
	if status >= 400 {
		if count, alert := g.noteFailure(ip, now); alert {
			g.sendFailureAlert(ctx, ip, count, status)
		}
	}
	g.outcomeMu.Lock()
	if g.outcomes == nil {
		g.outcomes = map[string]ipOutcomeState{}
	}
	if prev, ok := g.outcomes[ip]; ok && prev.status == status && now.Sub(prev.at) < ipOutcomeThrottle {
		g.outcomeMu.Unlock()
		return
	}
	g.outcomes[ip] = ipOutcomeState{status: status, at: now}
	g.outcomeMu.Unlock()
	if err := g.Repo.UpdateIPGuardOutcome(ctx, ip, status); err != nil && !errors.Is(err, domain.ErrNotFound) {
		log.Printf("ip guard: recording outcome for %s failed: %v", ip, err)
	}
}

// noteFailure counts one failed response (unsampled) and reports whether a
// Telegram alert should fire now, reserving a slot from the shared hourly
// alert budget. Alerts repeat at most once per ipGuardFailureWindow.
func (g *IPGuard) noteFailure(ip string, now time.Time) (int, bool) {
	if g.Notify == nil {
		return 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.failures == nil {
		g.failures = map[string]*ipFailureState{}
	}
	st := g.failures[ip]
	if st == nil || now.Sub(st.window) >= ipGuardFailureWindow {
		st = &ipFailureState{window: now}
		g.failures[ip] = st
	}
	st.count++
	if st.count < ipGuardFailureThreshold {
		return st.count, false
	}
	if !st.lastAlert.IsZero() && now.Sub(st.lastAlert) < ipGuardFailureWindow {
		return st.count, false
	}
	if !g.reserveAlertLocked(now) {
		return st.count, false
	}
	st.lastAlert = now
	return st.count, true
}

// reserveAlertLocked consumes one slot of the shared rolling-hour Telegram
// alert budget. Caller must hold g.mu.
func (g *IPGuard) reserveAlertLocked(now time.Time) bool {
	cutoff := now.Add(-time.Hour)
	kept := g.alertTimes[:0]
	for _, t := range g.alertTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	g.alertTimes = kept
	if len(g.alertTimes) >= ipGuardAlertLimit {
		return false
	}
	g.alertTimes = append(g.alertTimes, now)
	return true
}

func (g *IPGuard) sendFailureAlert(ctx context.Context, ip string, count, status int) {
	var geo domain.IPGeoInfo
	if addr, err := netip.ParseAddr(ip); err == nil {
		geo, _ = g.lookupGeo(ctx, addr.Unmap())
	}
	text := FormatIPGuardFailureAlert(ip, count, status, geo)
	send := func() {
		sendCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := g.Notify(sendCtx, text); err != nil {
			log.Printf("ip guard: repeated-failure alert for %s failed: %v", ip, err)
			return
		}
		log.Printf("ip guard: repeated-failure alert sent for %s (%d failures, last status %d)", ip, count, status)
	}
	if g.async {
		go send()
	} else {
		send()
	}
}

// FormatIPGuardFailureAlert builds the Telegram message for a burst of
// failed calls (e.g. repeated 401s) from one IP.
func FormatIPGuardFailureAlert(ip string, count, status int, geo domain.IPGeoInfo) string {
	var b strings.Builder
	b.WriteString("#IPBLOCK ⚠️ Nimbus IP Guard — repeated failed calls\n\n")
	fmt.Fprintf(&b, "IP: %s\n", ip)
	fmt.Fprintf(&b, "Failed calls: %d+ (last status %d)\n", count, status)
	if loc := FormatGeoLocation(geo); loc != "" {
		fmt.Fprintf(&b, "Location: %s\n", loc)
	}
	if geo.ASN != "" {
		if geo.ASNOrg != "" {
			fmt.Fprintf(&b, "ASN: %s %s\n", geo.ASN, geo.ASNOrg)
		} else {
			fmt.Fprintf(&b, "ASN: %s\n", geo.ASN)
		}
	}
	b.WriteString("\nThis IP has no successful call, so it is not in the list. If this isn't you, block it in Settings → Security (Add IP or CIDR manually).")
	return b.String()
}

// BackfillIPGuardGeo fills location/ASN for existing exact-IP entries that
// have none yet (e.g. recorded before the databases were downloaded).
// Returns how many entries were updated.
func (s *Services) BackfillIPGuardGeo(ctx context.Context) (int, error) {
	g := s.IPGuard
	if g == nil || g.Repo == nil || g.GeoLookup == nil {
		return 0, nil
	}
	entries, err := g.Repo.ListIPGuardEntries(ctx)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, e := range entries {
		if e.CountryCode != "" || e.ASN != "" {
			continue
		}
		addr, parseErr := netip.ParseAddr(e.Address)
		if parseErr != nil {
			continue // CIDR network entry
		}
		info, ok := g.lookupGeo(ctx, addr.Unmap())
		if !ok {
			continue
		}
		if err := g.Repo.UpdateIPGuardGeo(ctx, e.ID, info); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			return updated, err
		}
		updated++
	}
	if updated > 0 {
		g.Invalidate()
	}
	return updated, nil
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
	if !g.reserveAlertLocked(now) {
		g.mu.Unlock()
		log.Printf("ip guard: alert budget reached; new ip %s recorded without telegram alert", entry.Address)
		return
	}
	if g.alertAttempts == nil {
		g.alertAttempts = map[string]time.Time{}
	}
	g.alertAttempts[entry.Address] = now
	g.mu.Unlock()

	text := FormatIPGuardAlert(entry, g.CurrentMode())
	send := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := g.Notify(ctx, text); err != nil {
			log.Printf("ip guard: telegram alert for %s failed: %v", entry.Address, err)
			// Do not suppress the retry for an hour after a failed send.
			g.mu.Lock()
			if t, ok := g.alertAttempts[entry.Address]; ok && t.Equal(now) {
				delete(g.alertAttempts, entry.Address)
			}
			g.mu.Unlock()
			return
		}
		if g.Repo != nil {
			if err := g.Repo.MarkIPGuardNotified(ctx, entry.ID, g.now()); err != nil {
				log.Printf("ip guard: marking %s notified failed: %v", entry.Address, err)
			}
		}
		log.Printf("ip guard: new ip %s reported to telegram (mode %s)", entry.Address, g.CurrentMode())
	}
	if g.async {
		g.wg.Add(1)
		go func() {
			defer g.wg.Done()
			send()
		}()
	} else {
		send()
	}
}

// Wait blocks until in-flight async alerts have finished (their notify call
// and the follow-up MarkIPGuardNotified write). Callers closing the repo —
// tests included — should Wait first so no goroutine writes to a closed
// store or a directory being cleaned up.
func (g *IPGuard) Wait() {
	if g != nil {
		g.wg.Wait()
	}
}

// FormatIPGuardAlert builds the Telegram message for a new IP.
// phnomPenhZone is Asia/Phnom_Penh (ICT, UTC+7, no DST) as a fixed zone so
// alert timestamps are correct even without system tzdata.
var phnomPenhZone = time.FixedZone("ICT", 7*60*60)

// truncateRunes returns s with at most max runes, preserving rune boundaries.
func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

// FormatPhnomPenhTime formats t in Asia/Phnom_Penh time for alert messages.
func FormatPhnomPenhTime(t time.Time) string {
	return t.In(phnomPenhZone).Format("2006-01-02 15:04:05 MST (UTC+7)")
}

func FormatIPGuardAlert(entry domain.IPGuardEntry, mode IPGuardMode) string {
	verdict := "allowed for now (monitor mode)"
	if mode == IPGuardEnforce {
		verdict = "BLOCKED until you allow it (enforce mode)"
	}
	var b strings.Builder
	b.WriteString("#IPBLOCK 🛡️ Nimbus IP Guard — new IP seen\n\n")
	fmt.Fprintf(&b, "IP: %s\n", entry.Address)
	fmt.Fprintf(&b, "Status: %s\n", verdict)
	if !entry.FirstSeenAt.IsZero() {
		fmt.Fprintf(&b, "First seen: %s\n", FormatPhnomPenhTime(entry.FirstSeenAt))
	}
	if entry.LastPath != "" {
		trunc := truncateRunes(entry.LastPath, 512)
		fmt.Fprintf(&b, "Path: %s\n", trunc)
	}
	if entry.LastUserAgent != "" {
		trunc := truncateRunes(entry.LastUserAgent, 256)
		fmt.Fprintf(&b, "User-Agent: %s\n", trunc)
	}
	fmt.Fprintf(&b, "Requests so far: %d\n", entry.RequestCount)
	if loc := FormatGeoLocation(entry.Geo()); loc != "" {
		fmt.Fprintf(&b, "Location: %s\n", loc)
	}
	if entry.ASN != "" {
		if entry.ASNOrg != "" {
			fmt.Fprintf(&b, "ASN: %s %s\n", entry.ASN, entry.ASNOrg)
		} else {
			fmt.Fprintf(&b, "ASN: %s\n", entry.ASN)
		}
	}
	b.WriteString("\n")
	b.WriteString("If this is you: open Nimbus → Settings → Security → Allow (keep normal).\n")
	b.WriteString("If this is not you: open Nimbus → Settings → Security → Block.")
	return b.String()
}

// Login methods reported by NotifyLoginSuccess (human-readable, shown in
// the Telegram alert). The HTTP handlers pass these on every successful
// token mint.
const (
	LoginMethodTelegramSignIn = "Telegram sign-in"
	LoginMethodSessionResume  = "Session resume"
	LoginMethodPasskey        = "Passkey"
	LoginMethodTOTP           = "TOTP authenticator"
)

// AlertLoginSuccess reports one successful login from ip to the owner over
// Telegram (see NotifyLoginSuccess). Nil IP guard is a no-op.
func (s *Services) AlertLoginSuccess(method, ip, userAgent string) {
	if s == nil || s.IPGuard == nil {
		return
	}
	s.IPGuard.NotifyLoginSuccess(method, ip, userAgent)
}

// NotifyLoginSuccess sends the “login success” Telegram alert for a client
// IP: method, IP, time, geo/ASN and user agent. It fires for every
// successful login (Telegram sign-in, session resume, passkey/TOTP unlock),
// unlike the new-IP alert which fires once per IP. Safeguards, mirroring
// the other alerts: nothing when the guard is disabled (mode off) or no
// notifier is configured, loopback is never reported, repeats from the
// same IP within ipGuardLoginAlertThrottle are deduped (one sign-in can
// mint several tokens in a row), and the shared rolling-hour alert budget
// applies. Sending is async (15s timeout in the background) so a login
// response never waits on Telegram.
func (g *IPGuard) NotifyLoginSuccess(method, ip, userAgent string) {
	if g == nil || g.Notify == nil || !g.Enabled() {
		return
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return
	}
	ip = addr.String()
	now := g.now()
	g.mu.Lock()
	if g.loginAlerts == nil {
		g.loginAlerts = map[string]time.Time{}
	}
	if last, ok := g.loginAlerts[ip]; ok && now.Sub(last) < ipGuardLoginAlertThrottle {
		g.mu.Unlock()
		return
	}
	if !g.reserveAlertLocked(now) {
		g.mu.Unlock()
		log.Printf("ip guard: login alert budget reached; login from %s not reported", ip)
		return
	}
	g.loginAlerts[ip] = now
	g.mu.Unlock()

	geo, _ := g.lookupGeo(context.Background(), addr)
	text := FormatLoginSuccessAlert(method, ip, geo, userAgent, now)
	send := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := g.Notify(ctx, text); err != nil {
			log.Printf("ip guard: login-success alert for %s failed: %v", ip, err)
			return
		}
		log.Printf("ip guard: login-success alert sent for %s via %s", ip, method)
	}
	if g.async {
		g.wg.Add(1)
		go func() {
			defer g.wg.Done()
			send()
		}()
	} else {
		send()
	}
}

// FormatLoginSuccessAlert builds the Telegram message for a successful
// login. Tagged #LOGIN so login alerts are searchable separately from the
// #IPBLOCK new-IP alerts.
func FormatLoginSuccessAlert(method, ip string, geo domain.IPGeoInfo, userAgent string, at time.Time) string {
	var b strings.Builder
	b.WriteString("#LOGIN 🔐 Nimbus login success\n\n")
	fmt.Fprintf(&b, "Method: %s\n", method)
	fmt.Fprintf(&b, "IP: %s\n", ip)
	fmt.Fprintf(&b, "Time: %s\n", FormatPhnomPenhTime(at))
	if loc := FormatGeoLocation(geo); loc != "" {
		fmt.Fprintf(&b, "Location: %s\n", loc)
	}
	if geo.ASN != "" {
		if geo.ASNOrg != "" {
			fmt.Fprintf(&b, "ASN: %s %s\n", geo.ASN, geo.ASNOrg)
		} else {
			fmt.Fprintf(&b, "ASN: %s\n", geo.ASN)
		}
	}
	if ua := strings.TrimSpace(userAgent); ua != "" {
		if runes := []rune(ua); len(runes) > 256 {
			ua = string(runes[:256]) + "…"
		}
		fmt.Fprintf(&b, "User-Agent: %s\n", ua)
	}
	b.WriteString("\nIf this was not you, block this IP in Nimbus → Settings → Security and rotate your access key, passkeys, and TOTP secret.")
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
	Mode                 IPGuardMode           `json:"mode"`
	ModeSource           string                `json:"mode_source"` // "ui" | "environment"
	EnvMode              IPGuardMode           `json:"env_mode"`
	AlertConfigured      bool                  `json:"alert_configured"`
	AlertChannel         string                `json:"alert_channel,omitempty"`
	AlertDest            string                `json:"alert_dest"`        // storage|saved|bot|custom
	AlertDestSource      string                `json:"alert_dest_source"` // "ui" | "environment"
	AlertChatID          int64                 `json:"alert_chat_id,omitempty"`
	AlertBotConfigured   bool                  `json:"alert_bot_configured"`
	AlertBotChatID       string                `json:"alert_bot_chat_id,omitempty"`
	AlertBotAPIURL       string                `json:"alert_bot_api_url,omitempty"`
	CurrentIP            string                `json:"current_ip,omitempty"`
	EnvAllow             []string              `json:"env_allow"`
	EnvBlock             []string              `json:"env_block"`
	TrustedProxies       []string              `json:"trusted_proxies"`
	TrustedProxiesSource string                `json:"trusted_proxies_source"` // "ui" | "environment" | "defaults"
	EnvTrustedProxies    []string              `json:"env_trusted_proxies"`
	GeoReady             bool                  `json:"geo_ready"`
	CurrentGeo           *domain.IPGeoInfo     `json:"current_geo,omitempty"`
	PendingCount         int                   `json:"pending_count"`
	Entries              []domain.IPGuardEntry `json:"entries"`
}

// alertChannelLabel names the effective delivery path for display. Only
// the storage destination falls back (to Saved Messages); a bot or custom
// destination that is not configured stays there and reports an error
// instead of rerouting to the storage channel.
func alertChannelLabel(dest string, chatID int64, botConfigured bool, fallback string) string {
	switch dest {
	case IPAlertDestBot:
		if botConfigured {
			return "telegram bot"
		}
		return "telegram bot (not configured)"
	case IPAlertDestCustom:
		if chatID != 0 {
			return "telegram custom group"
		}
		return "telegram custom group (not configured)"
	case IPAlertDestSaved:
		return "telegram saved messages"
	default: // storage
		return "telegram storage channel"
	}
}

func (s *Services) IPGuardStatus(ctx context.Context, currentIP string) (IPGuardStatus, error) {
	status := IPGuardStatus{
		Mode: IPGuardOff, ModeSource: "environment", TrustedProxiesSource: "defaults",
		AlertDest: IPAlertDestStorage, AlertDestSource: "environment",
		EnvAllow: []string{}, EnvBlock: []string{}, EnvTrustedProxies: []string{},
		TrustedProxies: []string{}, Entries: []domain.IPGuardEntry{},
	}
	g := s.IPGuard
	if g == nil {
		status.CurrentIP = currentIP
		return status, nil
	}
	g.mu.Lock()
	status.Mode = g.mode
	status.EnvMode = g.envMode
	if g.modeFromUI {
		status.ModeSource = "ui"
	} else {
		status.ModeSource = "environment"
	}
	status.EnvTrustedProxies = append(status.EnvTrustedProxies, g.envProxies...)
	status.AlertDest = g.alertDest
	if g.alertDestFromUI {
		status.AlertDestSource = "ui"
	} else {
		status.AlertDestSource = "environment"
	}
	status.AlertChatID = g.alertChatID
	status.AlertBotConfigured = g.botConfiguredLocked()
	status.AlertBotChatID = g.botChatID
	status.AlertBotAPIURL = g.botAPIURL
	trusted := g.trustedProxies
	trustedFromUI := g.trustedFromUI
	envHasProxies := len(g.envProxies) > 0
	g.mu.Unlock()
	status.AlertConfigured = g.Notify != nil
	status.AlertChannel = alertChannelLabel(status.AlertDest, status.AlertChatID, status.AlertBotConfigured, g.NotifyChannel)
	status.CurrentIP = currentIP
	if g.GeoReady != nil {
		status.GeoReady = g.GeoReady()
	} else {
		status.GeoReady = g.GeoLookup != nil
	}
	if addr, err := netip.ParseAddr(strings.TrimSpace(currentIP)); err == nil {
		if info, ok := g.lookupGeo(ctx, addr.Unmap()); ok {
			status.CurrentGeo = &info
		}
	}
	status.EnvAllow = append(status.EnvAllow, g.AllowStatic...)
	status.EnvBlock = append(status.EnvBlock, g.BlockStatic...)
	switch {
	case trustedFromUI:
		status.TrustedProxiesSource = "ui"
	case envHasProxies:
		status.TrustedProxiesSource = "environment"
	default:
		status.TrustedProxiesSource = "defaults"
		trusted = DefaultTrustedProxyPrefixes()
	}
	if trusted == nil {
		trusted = []netip.Prefix{}
		if !trustedFromUI && !envHasProxies {
			trusted = DefaultTrustedProxyPrefixes()
		}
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
	// The list is successful-only: an entry appears once it has at least
	// one successful response (or immediately for manual allow/block
	// decisions). Failed-only sightings are still recorded (and burst-
	// alerted) but hidden here. Legacy rows predating outcome tracking
	// (LastStatus == 0) stay visible until an outcome is recorded.
	status.Entries = []domain.IPGuardEntry{}
	for _, e := range entries {
		if !ipGuardEntryVisible(e) {
			continue
		}
		status.Entries = append(status.Entries, e)
		if e.Decision == domain.IPGuardPending {
			status.PendingCount++
		}
	}
	return status, nil
}

// ipGuardEntryVisible reports whether an entry belongs in the IP list:
// successful calls only, plus manual allow/block decisions and legacy
// rows with no recorded outcome yet.
func ipGuardEntryVisible(e domain.IPGuardEntry) bool {
	if e.Decision == domain.IPGuardAllow || e.Decision == domain.IPGuardBlock {
		return true
	}
	return e.SuccessCount > 0 || e.LastStatus == 0
}

// IPGuardSettingsUpdate carries the UI settings form. Nil pointers leave
// that setting unchanged; Reset clears both UI overrides back to the
// environment values.
type IPGuardSettingsUpdate struct {
	Mode           *string   `json:"mode"`
	AlertDest      *string   `json:"alert_dest"`
	AlertChatID    *int64    `json:"alert_chat_id"`
	AlertBotToken  *string   `json:"alert_bot_token"`
	AlertBotChatID *string   `json:"alert_bot_chat_id"`
	AlertBotAPIURL *string   `json:"alert_bot_api_url"`
	TrustedProxies *[]string `json:"trusted_proxies"`
	Reset          bool      `json:"reset"`
}

// DecryptedIPGuardSettings returns a copy with the bot token decrypted for
// in-memory application. On decryption failure (e.g. rotated JWT secret)
// the token is dropped so the env fallback applies.
func (s *Services) DecryptedIPGuardSettings(in domain.IPGuardSettings) domain.IPGuardSettings {
	out := in
	if in.AlertBotToken != "" {
		plain, err := s.decryptTOTPSecret(in.AlertBotToken)
		if err != nil {
			log.Printf("ip guard: decrypting saved bot token failed: %v (falling back to env bot config)", err)
			out.AlertBotToken = ""
		} else {
			out.AlertBotToken = string(plain)
		}
	}
	return out
}

const ipGuardMaxTrustedProxies = 50

// UpdateIPGuardSettings persists UI settings and applies them immediately
// (no restart). Saving an empty trusted-proxies list explicitly trusts
// nobody; Reset returns mode and proxies to the environment values.
func (s *Services) UpdateIPGuardSettings(ctx context.Context, upd IPGuardSettingsUpdate) (domain.IPGuardSettings, error) {
	g := s.IPGuard
	if g == nil || g.Repo == nil {
		return domain.IPGuardSettings{}, fmt.Errorf("%w: ip guard is not configured", domain.ErrNotConfigured)
	}
	current, err := g.Repo.GetIPGuardSettings(ctx)
	if err != nil && !isNotFound(err) {
		return domain.IPGuardSettings{}, err
	}
	if err != nil {
		current = domain.IPGuardSettings{TrustedProxies: []string{}}
	}
	if upd.Reset {
		current.Mode = ""
		current.AlertDest = ""
		current.AlertChatID = 0
		current.AlertBotToken = ""
		current.AlertBotChatID = ""
		current.AlertBotAPIURL = ""
		current.TrustedProxies = []string{}
		current.TrustedSet = false
	} else {
		if upd.AlertBotToken != nil && strings.TrimSpace(*upd.AlertBotToken) != "" {
			enc, err := s.encryptTOTPSecret([]byte(strings.TrimSpace(*upd.AlertBotToken)))
			if err != nil {
				return domain.IPGuardSettings{}, err
			}
			current.AlertBotToken = enc
		}
		if upd.AlertBotChatID != nil {
			current.AlertBotChatID = strings.TrimSpace(*upd.AlertBotChatID)
		}
		if upd.AlertBotAPIURL != nil {
			apiURL := strings.TrimRight(strings.TrimSpace(*upd.AlertBotAPIURL), "/")
			if apiURL != "" && !validBotAPIURL(apiURL) {
				return domain.IPGuardSettings{}, fmt.Errorf("%w: alert_bot_api_url must be an https URL", domain.ErrValidation)
			}
			current.AlertBotAPIURL = apiURL
		}
		if upd.AlertDest != nil {
			dest := strings.ToLower(strings.TrimSpace(*upd.AlertDest))
			switch {
			case dest == "":
				// alert_dest:"" explicitly clears the UI override (back to env).
				current.AlertDest = ""
				current.AlertChatID = 0
			case validAlertDest(dest):
				current.AlertDest = dest
				if dest != IPAlertDestCustom {
					current.AlertChatID = 0
				}
			default:
				return domain.IPGuardSettings{}, fmt.Errorf("%w: alert_dest must be storage, saved, bot or custom", domain.ErrValidation)
			}
		}
		if upd.AlertChatID != nil {
			current.AlertChatID = *upd.AlertChatID
		}
		if upd.Mode != nil {
			if *upd.Mode == "" {
				// mode:"" explicitly clears the UI override (back to env).
				current.Mode = ""
			} else {
				switch IPGuardMode(*upd.Mode) {
				case IPGuardOff, IPGuardMonitor, IPGuardEnforce:
					current.Mode = *upd.Mode
				default:
					return domain.IPGuardSettings{}, fmt.Errorf("%w: mode must be monitor, enforce or off", domain.ErrValidation)
				}
			}
		}
		if upd.TrustedProxies != nil {
			normalized, err := normalizeTrustedProxyList(*upd.TrustedProxies)
			if err != nil {
				return domain.IPGuardSettings{}, err
			}
			current.TrustedProxies = normalized
			current.TrustedSet = true
		}
	}
	saved, err := g.Repo.SaveIPGuardSettings(ctx, current)
	if err != nil {
		return domain.IPGuardSettings{}, err
	}
	g.ApplyPersistedSettings(s.DecryptedIPGuardSettings(saved))
	log.Printf("ip guard: ui settings saved (mode=%q alert_dest=%q alert_chat_id=%d alert_bot=%v trusted_set=%v proxies=%v)", saved.Mode, saved.AlertDest, saved.AlertChatID, saved.AlertBotToken != "", saved.TrustedSet, saved.TrustedProxies)
	return saved, nil
}

func validBotAPIURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://127.0.0.1") || strings.HasPrefix(s, "http://localhost")
}

func normalizeTrustedProxyList(values []string) ([]string, error) {
	if len(values) > ipGuardMaxTrustedProxies {
		return nil, fmt.Errorf("%w: at most %d trusted proxies allowed", domain.ErrValidation, ipGuardMaxTrustedProxies)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		normalized, err := domain.NormalizeIPNetwork(v)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid trusted proxy %q", domain.ErrValidation, v)
		}
		if !seen[normalized] {
			seen[normalized] = true
			out = append(out, normalized)
		}
	}
	return out, nil
}

func isNotFound(err error) bool {
	return errors.Is(err, domain.ErrNotFound)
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
	newEntry := domain.IPGuardEntry{
		Address: normalized, Decision: decision, Label: strings.TrimSpace(label),
	}
	if addr, parseErr := netip.ParseAddr(normalized); parseErr == nil {
		if info, ok := s.IPGuard.lookupGeo(ctx, addr.Unmap()); ok {
			applyGeo(&newEntry, info)
		}
	}
	entry, err := s.IPGuard.Repo.UpsertIPGuardEntry(ctx, newEntry)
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
	text := "#IPBLOCK 🛡️ Nimbus IP Guard test alert\n" +
		"Time: " + FormatPhnomPenhTime(time.Now()) + "\n\n" +
		"If you can read this, new-IP and login alerts will reach you here.\n" +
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
