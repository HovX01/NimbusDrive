package app

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/haxqer/ip2geo"
	"github.com/haxqer/ip2geo/mmdb"
	"github.com/vrc/nimbus/internal/domain"
)

// IP geolocation/ASN via the free ip2geo databases (DB-IP Lite dataset,
// CC BY 4.0, published monthly by github.com/haxqer/ip2geo releases):
// a prebuilt city .geoc plus the ASN .mmdb converted in memory by
// ip2geo/mmdb. Files live in <data>/ip2geo and are auto-downloaded and
// refreshed monthly at startup (checksum-verified against the release
// checksums.txt). Lookup is local, allocation-light, and needs no API key.

const (
	defaultIP2GeoCityURL = "https://github.com/haxqer/ip2geo/releases/download/data-latest/dbip-city-lite.geoc.gz"
	defaultIP2GeoASNURL  = "https://github.com/haxqer/ip2geo/releases/download/data-latest/dbip-asn-lite.mmdb.gz"
	ip2GeoCityFile       = "dbip-city-lite.geoc"
	ip2GeoASNFile        = "dbip-asn-lite.mmdb"
	ip2GeoFreshFor       = 35 * 24 * time.Hour
	ip2GeoMaxDownload    = 300 << 20 // compressed and decompressed caps
)

type ipGeoReaders struct {
	city *ip2geo.Reader
	asn  *ip2geo.Reader
}

// IPGeoService serves IP → location/ASN lookups from the local databases.
type IPGeoService struct {
	dir     string
	cityURL string
	asnURL  string
	client  *http.Client
	current atomic.Pointer[ipGeoReaders]
	// OnRefresh, when set, runs after databases are swapped in following a
	// background download (used to backfill existing IP guard entries).
	OnRefresh func()
}

func NewIPGeoService(dir, cityURL, asnURL string) *IPGeoService {
	if strings.TrimSpace(cityURL) == "" {
		cityURL = defaultIP2GeoCityURL
	}
	if strings.TrimSpace(asnURL) == "" {
		asnURL = defaultIP2GeoASNURL
	}
	return &IPGeoService{
		dir: dir, cityURL: cityURL, asnURL: asnURL,
		client: &http.Client{Timeout: 180 * time.Second},
	}
}

func (s *IPGeoService) cityPath() string { return filepath.Join(s.dir, ip2GeoCityFile) }
func (s *IPGeoService) asnPath() string  { return filepath.Join(s.dir, ip2GeoASNFile) }

// Ready reports whether at least one database is loaded.
func (s *IPGeoService) Ready() bool { return s.current.Load() != nil }

// Lookup resolves a public IP to location/ASN. Private, loopback, link-local
// and Cloudflare edge addresses are not looked up (their answers would be
// meaningless in the guard UI).
func (s *IPGeoService) Lookup(_ context.Context, ip string) (domain.IPGeoInfo, bool) {
	readers := s.current.Load()
	if readers == nil {
		return domain.IPGeoInfo{}, false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return domain.IPGeoInfo{}, false
	}
	addr = addr.Unmap()
	if !isPublicIPAddr(addr) {
		return domain.IPGeoInfo{}, false
	}
	var info domain.IPGeoInfo
	found := false
	if readers.city != nil {
		if rec, ok := readers.city.Lookup(addr); ok {
			info.CountryCode = rec.CountryISO
			info.CountryName = rec.CountryName
			info.Region = rec.RegionName
			info.City = rec.City
			if info.CountryCode != "" || info.City != "" || info.Region != "" || info.CountryName != "" {
				found = true
			}
		}
	}
	if readers.asn != nil {
		if asn, ok := readers.asn.ASN(addr); ok && asn.Number != 0 {
			info.ASN = "AS" + strconv.FormatUint(uint64(asn.Number), 10)
			info.ASNOrg = asn.Organization
			found = true
		}
	}
	return info, found
}

// isPublicIPAddr reports whether addr is a routable public address worth a
// geolocation lookup.
func isPublicIPAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsLoopback() || addr.IsMulticast() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() {
		return false
	}
	for _, network := range []string{
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
		"169.254.0.0/16", "192.0.0.0/24", "198.18.0.0/15",
		"fc00::/7", "fe80::/10", "2001:db8::/32",
	} {
		if domain.IPInNetwork(addr, network) {
			return false
		}
	}
	return !isCloudflareIP(addr)
}

// LoadExisting opens whatever database files already exist in the dir.
func (s *IPGeoService) LoadExisting() error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return err
	}
	readers, err := s.openReaders()
	if err != nil {
		return err
	}
	if readers == nil {
		return fmt.Errorf("no ip2geo databases found in %s", s.dir)
	}
	s.current.Store(readers)
	log.Printf("ip2geo: loaded databases from %s (city=%v asn=%v)", s.dir, readers.city != nil, readers.asn != nil)
	return nil
}

func (s *IPGeoService) openReaders() (*ipGeoReaders, error) {
	readers := &ipGeoReaders{}
	loaded := false
	if _, err := os.Stat(s.cityPath()); err == nil {
		r, err := ip2geo.Open(s.cityPath())
		if err != nil {
			log.Printf("ip2geo: opening city database failed: %v", err)
		} else {
			readers.city = r
			loaded = true
			meta := r.Metadata()
			log.Printf("ip2geo: city database profile=%s source=%s build=%s", meta.Profile, meta.SourceType, meta.BuildTime.UTC().Format("2006-01-02"))
		}
	}
	if _, err := os.Stat(s.asnPath()); err == nil {
		r, err := mmdb.Open(s.asnPath(), mmdb.Options{Profile: ip2geo.ProfileASN})
		if err != nil {
			log.Printf("ip2geo: opening asn database failed: %v", err)
		} else {
			readers.asn = r
			loaded = true
		}
	}
	if !loaded {
		return nil, nil
	}
	return readers, nil
}

// RefreshAsync downloads missing/stale databases in the background, then
// swaps in fresh readers. Failures are logged and keep the old databases.
func (s *IPGeoService) RefreshAsync(ctx context.Context) {
	go func() {
		changed := false
		for _, asset := range []struct{ url, dest string }{
			{s.cityURL, s.cityPath()},
			{s.asnURL, s.asnPath()},
		} {
			if !ip2GeoFileStale(asset.dest) {
				continue
			}
			if err := s.downloadAsset(ctx, asset.url, asset.dest); err != nil {
				log.Printf("ip2geo: download %s failed: %v", asset.url, err)
				continue
			}
			log.Printf("ip2geo: updated %s", filepath.Base(asset.dest))
			changed = true
		}
		if changed {
			if readers, err := s.openReaders(); err == nil && readers != nil {
				s.current.Store(readers)
				log.Println("ip2geo: databases refreshed")
				if s.OnRefresh != nil {
					s.OnRefresh()
				}
			} else if err != nil {
				log.Printf("ip2geo: reloading refreshed databases failed: %v", err)
			}
		}
	}()
}

func ip2GeoFileStale(p string) bool {
	info, err := os.Stat(p)
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) > ip2GeoFreshFor
}

// downloadAsset fetches a .gz asset, verifies its SHA-256 against the
// release checksums.txt, decompresses to a temp file in the same directory,
// and renames it over dest (never rewriting a mapped file in place).
func (s *IPGeoService) downloadAsset(ctx context.Context, rawURL, dest string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return fmt.Errorf("refusing non-https download url %q", rawURL)
	}
	asset := path.Base(u.Path)
	wantSum, err := s.fetchChecksum(ctx, u)
	if err != nil {
		return fmt.Errorf("checksum for %s: %w", asset, err)
	}
	expected, ok := wantSum[asset]
	if !ok || expected == "" {
		return fmt.Errorf("no checksum entry for %s", asset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: status %s", rawURL, resp.Status)
	}
	tmp, err := os.CreateTemp(s.dir, ".ip2geo-download-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	hasher := sha256.New()
	tee := io.TeeReader(io.LimitReader(resp.Body, ip2GeoMaxDownload), hasher)
	gz, err := gzip.NewReader(tee)
	if err != nil {
		return fmt.Errorf("gunzip %s: %w", asset, err)
	}
	defer gz.Close()
	if _, err := io.Copy(tmp, io.LimitReader(gz, ip2GeoMaxDownload)); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", asset, err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Drain any bytes the gzip reader buffered past the stream end so the
	// checksum always covers the complete downloaded file.
	_, _ = io.Copy(io.Discard, io.LimitReader(tee, ip2GeoMaxDownload))
	got := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", asset, got, expected)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

func isLoopbackHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// fetchChecksum downloads checksums.txt located next to the asset and
// returns name → sha256 hex.
func (s *IPGeoService) fetchChecksum(ctx context.Context, assetURL *url.URL) (map[string]string, error) {
	dirURL := *assetURL
	dirURL.Path = path.Join(path.Dir(assetURL.Path), "checksums.txt")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dirURL.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			out[path.Base(fields[len(fields)-1])] = strings.ToLower(fields[0])
		}
	}
	return out, nil
}
