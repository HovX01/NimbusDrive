package domain

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// IPGuardDecision is the owner's verdict for a client IP/network.
// Pending entries are auto-detected IPs the owner has not reviewed yet:
// they are allowed (and reported over Telegram) in monitor mode and
// rejected in enforce mode. Allow is the whitelist ("keep normal"),
// block is the blacklist.
type IPGuardDecision string

const (
	IPGuardAllow   IPGuardDecision = "allow"
	IPGuardBlock   IPGuardDecision = "block"
	IPGuardPending IPGuardDecision = "pending"
)

// IPGeoInfo is the geolocation/ASN enrichment for a public IP, from the
// local ip2geo (DB-IP Lite) databases. ASN is formatted like "AS15169".
type IPGeoInfo struct {
	CountryCode string `json:"country_code,omitempty"`
	CountryName string `json:"country_name,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	ASN         string `json:"asn,omitempty"`
	ASNOrg      string `json:"asn_org,omitempty"`
}

// IPGuardEntry is one known client IP or CIDR network. Address is a
// canonical single IP (e.g. "203.0.113.7") for auto-detected entries or a
// masked CIDR (e.g. "192.168.1.0/24") for manually added networks. The Geo
// fields are filled by the lookup provider when available; empty for
// private/loopback/CIDR addresses or when no database is loaded.
type IPGuardEntry struct {
	ID            string          `json:"id"`
	Address       string          `json:"address"`
	Decision      IPGuardDecision `json:"decision"`
	Label         string          `json:"label,omitempty"`
	FirstSeenAt   time.Time       `json:"first_seen_at"`
	LastSeenAt    time.Time       `json:"last_seen_at"`
	RequestCount  int64           `json:"request_count"`
	LastPath      string          `json:"last_path,omitempty"`
	LastUserAgent string          `json:"last_user_agent,omitempty"`
	NotifiedAt    *time.Time      `json:"notified_at,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	CountryCode   string          `json:"country_code,omitempty"`
	CountryName   string          `json:"country_name,omitempty"`
	Region        string          `json:"region,omitempty"`
	City          string          `json:"city,omitempty"`
	ASN           string          `json:"asn,omitempty"`
	ASNOrg        string          `json:"asn_org,omitempty"`
	// Outcome counters sampled from completed responses (<400 vs >=400);
	// entries appear on the first call, successful or not.
	SuccessCount int `json:"success_count"`
	FailedCount  int `json:"failed_count"`
	LastStatus   int `json:"last_status,omitempty"`
}

// Geo returns the entry's geolocation enrichment.
func (e IPGuardEntry) Geo() IPGeoInfo {
	return IPGeoInfo{
		CountryCode: e.CountryCode, CountryName: e.CountryName,
		Region: e.Region, City: e.City, ASN: e.ASN, ASNOrg: e.ASNOrg,
	}
}

// NormalizeIPNetwork validates an IP or CIDR and returns its canonical
// form: a plain IP stays an IP, a CIDR is masked (host bits cleared).
func NormalizeIPNetwork(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("%w: ip address required", ErrValidation)
	}
	if strings.Contains(s, "/") {
		prefix, err := netip.ParsePrefix(s)
		if err != nil {
			return "", fmt.Errorf("%w: invalid CIDR %q", ErrValidation, s)
		}
		return prefix.Masked().String(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", fmt.Errorf("%w: invalid IP address %q", ErrValidation, s)
	}
	return addr.Unmap().String(), nil
}

// IPPrefix parses an IP or CIDR into a prefix (single IPs become /32 or /128).
func IPPrefix(s string) (netip.Prefix, error) {
	normalized, err := NormalizeIPNetwork(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if strings.Contains(normalized, "/") {
		return netip.ParsePrefix(normalized)
	}
	addr, err := netip.ParseAddr(normalized)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// IPInNetwork reports whether addr falls inside an IP/CIDR network string.
func IPInNetwork(addr netip.Addr, network string) bool {
	prefix, err := IPPrefix(network)
	if err != nil {
		return false
	}
	return prefix.Contains(addr.Unmap())
}

// IPGuardSettings are the UI-managed IP guard settings (Settings →
// Security). Empty Mode/AlertDest and TrustedSet=false mean "no UI
// override": the environment defaults (NIMBUS_IP_GUARD_MODE /
// NIMBUS_TRUSTED_PROXIES / NIMBUS_IP_ALERT_*) apply. An explicitly saved
// empty TrustedProxies list (TrustedSet=true) means trust nobody's
// forwarding headers. AlertDest is "storage" (Nimbus Storage channel),
// "saved" (Saved Messages), "bot" (configured alert bot), or "custom"
// (any group/channel/user by AlertChatID, MTProto or Bot-API style).
type IPGuardSettings struct {
	Mode        string `json:"mode,omitempty"`
	AlertDest   string `json:"alert_dest,omitempty"`
	AlertChatID int64  `json:"alert_chat_id,omitempty"`
	// AlertBotToken is the UI-saved bot token. At rest it is AES-GCM
	// ciphertext (see app IP guard settings); never exposed via the API.
	AlertBotToken  string    `json:"-"`
	AlertBotChatID string    `json:"alert_bot_chat_id,omitempty"`
	AlertBotAPIURL string    `json:"alert_bot_api_url,omitempty"`
	TrustedProxies []string  `json:"trusted_proxies"`
	TrustedSet     bool      `json:"trusted_set"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// IPGuardRepository persists IP whitelist/blacklist decisions and the
// auto-detected (pending) IPs awaiting review. List returned entries are
// small in number (a personal drive), so matching is done by the caller.
type IPGuardRepository interface {
	GetIPGuardSettings(ctx context.Context) (IPGuardSettings, error)
	SaveIPGuardSettings(ctx context.Context, settings IPGuardSettings) (IPGuardSettings, error)
	ListIPGuardEntries(ctx context.Context) ([]IPGuardEntry, error)
	GetIPGuardEntry(ctx context.Context, id string) (IPGuardEntry, error)
	GetIPGuardByAddress(ctx context.Context, address string) (IPGuardEntry, error)
	// RecordIPSeen upserts an auto-detected single-IP sighting: it inserts a
	// pending entry on first sight (created=true) or bumps the counters and
	// last-seen fields on later sightings.
	RecordIPSeen(ctx context.Context, entry IPGuardEntry) (IPGuardEntry, bool, error)
	// UpsertIPGuardEntry creates or updates a manually managed allow/block entry.
	UpsertIPGuardEntry(ctx context.Context, entry IPGuardEntry) (IPGuardEntry, error)
	UpdateIPGuardEntry(ctx context.Context, id string, decision IPGuardDecision, label string) (IPGuardEntry, error)
	DeleteIPGuardEntry(ctx context.Context, id string) error
	MarkIPGuardNotified(ctx context.Context, id string, at time.Time) error
	// UpdateIPGuardGeo backfills geolocation/ASN fields for an entry.
	UpdateIPGuardGeo(ctx context.Context, id string, geo IPGeoInfo) error
	// UpdateIPGuardOutcome records one completed response for the exact-IP
	// entry at address (success when status < 400, otherwise failure).
	// ErrNotFound when no exact-IP entry exists (CIDR-covered/static/loopback).
	UpdateIPGuardOutcome(ctx context.Context, address string, status int) error
}
