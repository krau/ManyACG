package runtimecfg

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

type RestConfig struct {
	Site             SiteConfig        `toml:"site" mapstructure:"site" json:"site" yaml:"site"`
	Addr             string            `toml:"addr" mapstructure:"addr" json:"addr" yaml:"addr"`
	AdminAddr        string            `toml:"admin_addr" mapstructure:"admin_addr" json:"admin_addr" yaml:"admin_addr"`
	Base             string            `toml:"base" mapstructure:"base" json:"base" yaml:"base"` // https://example.com/some-reserve-path
	GeoIPDB          string            `toml:"geoip_db" mapstructure:"geoip_db" json:"geoip_db" yaml:"geoip_db"`
	StoragePathRules []StoragePathRule `toml:"storage_path_rule" mapstructure:"storage_path_rule" json:"storage_path_rule" yaml:"storage_path_rule"`
	// rate limit
	Limit  LimiterConfig   `toml:"limit" mapstructure:"limit" json:"limit" yaml:"limit"`
	Cache  RestCacheConfig `toml:"cache" mapstructure:"cache" json:"cache" yaml:"cache"`
	Enable bool            `toml:"enable" mapstructure:"enable" json:"enable" yaml:"enable"`
}

func (c RestConfig) Validate(mainNode bool) error {
	addr := strings.TrimSpace(c.Addr)
	adminAddr := strings.TrimSpace(c.AdminAddr)
	if adminAddr != "" && !mainNode {
		return fmt.Errorf("rest.admin_addr requires app.role = main")
	}
	if c.Enable && addr != "" {
		if _, _, err := parseListenAddr("rest.addr", addr); err != nil {
			return err
		}
	}
	if adminAddr != "" {
		adminHost, adminPort, err := parseListenAddr("rest.admin_addr", adminAddr)
		if err != nil {
			return err
		}
		if c.Enable && addr != "" {
			pubHost, pubPort, err := parseListenAddr("rest.addr", addr)
			if err != nil {
				return err
			}
			if pubPort == adminPort && pubPort != 0 {
				same, overlap := compareListenHosts(pubHost, adminHost)
				if !same && overlap {
					return fmt.Errorf("rest.admin_addr (%s) overlaps with rest.addr (%s) on port %d", adminAddr, addr, pubPort)
				}
			}
		}
	}
	return nil
}

// SeparateAdminListener reports whether the admin API should bind its own dedicated listener
// instead of mounting on the main public server.
func (c RestConfig) SeparateAdminListener(mainNode bool) bool {
	if !mainNode {
		return false
	}
	adminAddr := strings.TrimSpace(c.AdminAddr)
	if adminAddr == "" {
		return false
	}
	if !c.Enable {
		return true
	}
	addr := strings.TrimSpace(c.Addr)
	if addr == "" {
		return true
	}
	pubHost, pubPort, err1 := parseListenAddr("rest.addr", addr)
	adminHost, adminPort, err2 := parseListenAddr("rest.admin_addr", adminAddr)
	if err1 != nil || err2 != nil {
		return adminAddr != addr
	}
	if pubPort != adminPort {
		return true
	}
	same, _ := compareListenHosts(pubHost, adminHost)
	return !same
}

func parseListenAddr(field, raw string) (string, int, error) {
	if strings.Contains(raw, "://") {
		return "", 0, fmt.Errorf("%s must be a host:port address without a scheme", field)
	}
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return "", 0, fmt.Errorf("%s (%q) is not a valid host:port address: %w", field, raw, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", 0, fmt.Errorf("%s (%q) has an invalid port", field, raw)
	}
	return host, port, nil
}

func isWildcardHost(host string) bool {
	if host == "" {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsUnspecified()
	}
	return false
}

func compareListenHosts(a, b string) (same bool, overlap bool) {
	wa, wb := isWildcardHost(a), isWildcardHost(b)
	if wa && wb {
		return true, true
	}
	if wa || wb {
		return false, true
	}
	ipa, errA := netip.ParseAddr(a)
	ipb, errB := netip.ParseAddr(b)
	if errA == nil && errB == nil {
		eq := ipa.Unmap() == ipb.Unmap()
		return eq, eq
	}
	eq := strings.EqualFold(a, b)
	return eq, eq
}

type RestCacheConfig struct {
	Disable    bool `toml:"disable" mapstructure:"disable" json:"disable" yaml:"disable"`
	DefaultTTL int  `toml:"default_ttl" mapstructure:"default_ttl" json:"default_ttl" yaml:"default_ttl"` // seconds
}

type StoragePathRule struct {
	MatchPrefix string   `toml:"match_prefix" mapstructure:"match_prefix" json:"match_prefix" yaml:"match_prefix"`
	StorageType string   `toml:"storage_type" mapstructure:"storage_type" json:"storage_type" yaml:"storage_type"`
	TrimPrefix  string   `toml:"trim_prefix" mapstructure:"trim_prefix" json:"trim_prefix" yaml:"trim_prefix"`
	JoinPrefix  []string `toml:"join_prefix" mapstructure:"join_prefix" json:"join_prefix" yaml:"join_prefix"`
}

type SiteConfig struct {
	Title string `toml:"title" mapstructure:"title" json:"title" yaml:"title"`
	Desc  string `toml:"desc" mapstructure:"desc" json:"desc" yaml:"desc"`
	Name  string `toml:"name" mapstructure:"name" json:"name" yaml:"name"`
	Email string `toml:"email" mapstructure:"email" json:"email" yaml:"email"`
	URL   string `toml:"url" mapstructure:"url" json:"url" yaml:"url"`
}

type LimiterConfig struct {
	Enable bool `toml:"enable" mapstructure:"enable" json:"enable" yaml:"enable"`
	// in seconds
	Expiration  int    `toml:"expiration" mapstructure:"expiration" json:"expiration" yaml:"expiration"`
	Max         int    `toml:"max" mapstructure:"max" json:"max" yaml:"max"`
	BypassToken string `toml:"bypass_token" mapstructure:"bypass_token" json:"bypass_token" yaml:"bypass_token"`
}
