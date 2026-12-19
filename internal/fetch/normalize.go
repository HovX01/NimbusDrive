package fetch

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// keepQueryKeys are query params worth keeping after clean (Cobalt-style).
var keepQueryKeys = map[string]struct{}{
	"v": {}, "z": {}, "p": {}, "list": {}, "index": {},
}

// NormalizeURL expands short links and strips tracking junk before download.
func NormalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("url required")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return "", fmt.Errorf("url must start with http:// or https://")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid url")
	}
	if u.User != nil {
		return "", fmt.Errorf("url must not contain credentials")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		if isBlockedIP(ip) {
			return "", fmt.Errorf("private addresses not allowed")
		}
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "metadata.google.internal" {
		return "", fmt.Errorf("host not allowed")
	}
	u = aliasURL(u)
	u = cleanURL(u)
	return u.String(), nil
}

func aliasURL(u *url.URL) *url.URL {
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")

	switch {
	case host == "youtu.be" && len(parts) >= 1 && parts[0] != "":
		return mustParse("https://www.youtube.com/watch?v=" + url.QueryEscape(parts[0]))

	case (host == "youtube.com" || host == "www.youtube.com" || host == "m.youtube.com") &&
		len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "live"):
		return mustParse("https://www.youtube.com/watch?v=" + url.QueryEscape(parts[1]))

	case host == "x.com" || host == "www.x.com" || host == "mobile.twitter.com" ||
		host == "vxtwitter.com" || host == "fixvx.com":
		u2 := *u
		u2.Host = "twitter.com"
		return &u2

	case host == "vm.tiktok.com" || host == "vt.tiktok.com" || host == "m.tiktok.com":
		u2 := *u
		u2.Scheme = "https"
		return &u2

	case host == "dai.ly" && len(parts) >= 1:
		return mustParse("https://www.dailymotion.com/video/" + url.PathEscape(parts[0]))

	case host == "v.redd.it" && len(parts) >= 1:
		return mustParse("https://www.reddit.com/video/" + url.PathEscape(parts[0]))

	case host == "clips.twitch.tv" && len(parts) >= 1:
		return mustParse("https://www.twitch.tv/_/clip/" + url.PathEscape(parts[0]))
	}
	return u
}

func cleanURL(u *url.URL) *url.URL {
	q := u.Query()
	if len(q) == 0 {
		u.Fragment = ""
		return u
	}
	kept := url.Values{}
	for k, vals := range q {
		lk := strings.ToLower(k)
		if _, ok := keepQueryKeys[lk]; ok {
			kept[k] = vals
		}
	}
	u2 := *u
	u2.RawQuery = kept.Encode()
	u2.Fragment = ""
	return &u2
}

func mustParse(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// DetectService returns a short service name for UI / error context.
func DetectService(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "unknown"
	}
	h := strings.ToLower(u.Hostname())
	switch {
	case hostMatches(h, "youtube.com", "youtu.be", "youtube-nocookie.com"):
		return "youtube"
	case hostMatches(h, "tiktok.com"):
		return "tiktok"
	case hostMatches(h, "instagram.com"):
		return "instagram"
	case hostMatches(h, "twitter.com", "x.com"):
		return "twitter"
	case hostMatches(h, "reddit.com", "redd.it"):
		return "reddit"
	case hostMatches(h, "vimeo.com"):
		return "vimeo"
	case hostMatches(h, "soundcloud.com"):
		return "soundcloud"
	case hostMatches(h, "facebook.com", "fb.watch", "fb.com"):
		return "facebook"
	case hostMatches(h, "twitch.tv"):
		return "twitch"
	default:
		return "web"
	}
}

// validatePublicHost resolves a fetch URL's host and rejects non-public
// targets before the URL is handed to native extractors, yt-dlp or a sidecar.
func validatePublicHost(ctx context.Context, u *url.URL) error {
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("invalid url")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return fmt.Errorf("private addresses not allowed")
		}
		return nil
	}
	h := strings.ToLower(host)
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "metadata.google.internal" {
		return fmt.Errorf("host not allowed")
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("cannot resolve host %q", host)
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return fmt.Errorf("host %q resolves to a non-public address", host)
		}
	}
	return nil
}

// hostMatches reports whether host is exactly one of domains or a subdomain
// of one. Substring matching would classify attacker.facebook.example as
// Facebook and leak provider credentials to it.
func hostMatches(host string, domains ...string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
