// Package config reads start-up configuration from environment variables.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Config is the process configuration (everything else lives in settings).
type Config struct {
	SourceDSN string
	DataDir   string // runtime data (SQLite); no need to back up
	// ConfigDir holds the configuration worth backing up: settings.json,
	// auth.json and (without SECRET_KEY) secret.key.
	ConfigDir       string
	Listen          string
	BasePath        string
	AdminPassword   string
	SecretKey       string
	VendorRulesSeed string
	SettingsSeed    string
	TrustedProxies  []*net.IPNet
	LogLevel        string
}

// DefaultTrustedProxies covers loopback and private ranges (docker bridges),
// because a host Nginx reaches a published port through the docker gateway.
const DefaultTrustedProxies = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7"

// Load reads the environment.
func Load() (Config, error) {
	c := Config{
		SourceDSN:       os.Getenv("SOURCE_DSN"),
		DataDir:         env("DATA_DIR", "/data"),
		ConfigDir:       env("CONFIG_DIR", "/config"),
		Listen:          env("LISTEN_ADDR", ":8090"),
		BasePath:        os.Getenv("BASE_PATH"),
		AdminPassword:   os.Getenv("ADMIN_PASSWORD"),
		SecretKey:       os.Getenv("SECRET_KEY"),
		VendorRulesSeed: os.Getenv("VENDOR_RULES_SEED"),
		SettingsSeed:    os.Getenv("SETTINGS_SEED"),
		LogLevel:        env("LOG_LEVEL", "info"),
	}
	if c.SourceDSN == "" {
		return c, fmt.Errorf("缺少环境变量 SOURCE_DSN（只读账号的 MySQL DSN）")
	}
	if c.BasePath != "" {
		bp, err := NormalizeBasePath(c.BasePath)
		if err != nil {
			return c, err
		}
		c.BasePath = bp
	}
	nets, err := ParseCIDRs(env("TRUSTED_PROXIES", DefaultTrustedProxies))
	if err != nil {
		return c, err
	}
	c.TrustedProxies = nets
	return c, nil
}

// ConfDir returns the configuration directory (DataDir/config when unset,
// e.g. in tests).
func (c Config) ConfDir() string {
	if c.ConfigDir != "" {
		return c.ConfigDir
	}
	return filepath.Join(c.DataDir, "config")
}

// NormalizeBasePath returns "/x/y/" form and rejects odd characters.
func NormalizeBasePath(p string) (string, error) {
	p = "/" + strings.Trim(strings.TrimSpace(p), "/") + "/"
	if p == "//" || p == "/" {
		return "", fmt.Errorf("BASE_PATH 不能是根路径")
	}
	for _, r := range p {
		if !(r == '/' || r == '-' || r == '_' || r == '.' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return "", fmt.Errorf("BASE_PATH 只能包含字母、数字、- _ . /")
		}
	}
	return p, nil
}

// ParseCIDRs parses a comma separated list of CIDRs or IPs.
func ParseCIDRs(s string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			if ip := net.ParseIP(part); ip != nil {
				if ip.To4() != nil {
					part += "/32"
				} else {
					part += "/128"
				}
			}
		}
		_, n, err := net.ParseCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("TRUSTED_PROXIES 格式错误 %q: %w", part, err)
		}
		out = append(out, n)
	}
	return out, nil
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
