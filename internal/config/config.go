// Package config loads the runtime configuration once at startup
// (contracts/runtime.md); changes take effect after restart.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds runtime settings read once at startup (contracts/runtime.md).
type Config struct {
	Port                int
	ListenAddr          string
	AllowedOrigins      []string
	PublicURL           string // Derived LAN URL for invite links; not a YAML option.
	DataDir             string // absolute
	MaxFileBytes        int64
	MaxRoomBytes        int64
	MemberGracePeriod   time.Duration
	OwnerOfflineTimeout time.Duration
	SweepRoomInterval   time.Duration
	EmptyRetention      time.Duration
	TLSCertFile         string
	TLSKeyFile          string
}

// Default returns the documented defaults with DataDir relative to dir.
func Default(dir string) Config {
	cfg := Config{
		Port:                8080,
		ListenAddr:          ":8080",
		PublicURL:           "http://localhost:8080",
		DataDir:             filepath.Join(dir, "data"),
		MaxFileBytes:        1_000_000_000,
		MaxRoomBytes:        20_000_000_000,
		MemberGracePeriod:   60 * time.Second,
		OwnerOfflineTimeout: 30 * time.Minute,
		SweepRoomInterval:   10 * time.Second,
		EmptyRetention:      7 * 24 * time.Hour,
	}
	cfg.setAddresses(localIPs())
	return cfg
}

type rawConfig struct {
	Port                *strictInt `yaml:"port"`
	DataDir             *string    `yaml:"data_dir"`
	MaxFileBytes        *strictInt `yaml:"max_file_bytes"`
	MaxRoomBytes        *strictInt `yaml:"max_room_bytes"`
	MemberGracePeriod   *string    `yaml:"member_grace_period"`
	OwnerOfflineTimeout *string    `yaml:"owner_offline_timeout"`
	SweepRoomInterval   *string    `yaml:"sweep_room_interval"`
	EmptyRetentionDays  *strictInt `yaml:"empty_retention_days"`
	TLSCertFile         *string    `yaml:"tls_cert_file"`
	TLSKeyFile          *string    `yaml:"tls_key_file"`
}

// Load reads a YAML config file. Omitted fields take defaults; explicit
// invalid values and unknown fields are rejected.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(b, filepath.Dir(abs))
}

// Parse parses YAML; relative paths resolve against dir.
func Parse(data []byte, dir string) (Config, error) {
	var raw rawConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	cfg := Default(dir)
	if raw.Port != nil {
		if *raw.Port < 1 || *raw.Port > 65535 {
			return Config{}, errors.New("config: port must be an integer between 1 and 65535")
		}
		cfg.Port = int(*raw.Port)
	}
	if raw.DataDir != nil {
		if *raw.DataDir == "" {
			return Config{}, errors.New("config: data_dir must not be empty")
		}
		cfg.DataDir = *raw.DataDir
		if !filepath.IsAbs(cfg.DataDir) {
			cfg.DataDir = filepath.Join(dir, cfg.DataDir)
		}
	}
	if raw.MaxFileBytes != nil {
		cfg.MaxFileBytes = int64(*raw.MaxFileBytes)
	}
	if raw.MaxRoomBytes != nil {
		cfg.MaxRoomBytes = int64(*raw.MaxRoomBytes)
	}
	var err error
	if raw.MemberGracePeriod != nil {
		if cfg.MemberGracePeriod, err = parsePositiveDuration("member_grace_period", *raw.MemberGracePeriod); err != nil {
			return Config{}, err
		}
	}
	if raw.OwnerOfflineTimeout != nil {
		if cfg.OwnerOfflineTimeout, err = parsePositiveDuration("owner_offline_timeout", *raw.OwnerOfflineTimeout); err != nil {
			return Config{}, err
		}
	}
	if raw.SweepRoomInterval != nil {
		if cfg.SweepRoomInterval, err = parsePositiveDuration("sweep_room_interval", *raw.SweepRoomInterval); err != nil {
			return Config{}, err
		}
	}
	if raw.EmptyRetentionDays != nil {
		retentionDays := int64(*raw.EmptyRetentionDays)
		if retentionDays <= 0 {
			return Config{}, errors.New("config: empty_retention_days must be a positive integer")
		}
		if retentionDays > int64(math.MaxInt64/int64(24*time.Hour)) {
			return Config{}, errors.New("config: empty_retention_days overflows")
		}
		cfg.EmptyRetention = time.Duration(retentionDays) * 24 * time.Hour
	}
	if raw.TLSCertFile != nil {
		cfg.TLSCertFile = *raw.TLSCertFile
	}
	if raw.TLSKeyFile != nil {
		cfg.TLSKeyFile = *raw.TLSKeyFile
	}
	for _, tlsPath := range []*string{&cfg.TLSCertFile, &cfg.TLSKeyFile} {
		if *tlsPath != "" && !filepath.IsAbs(*tlsPath) {
			*tlsPath = filepath.Join(dir, *tlsPath)
		}
	}
	cfg.setAddresses(localIPs())
	return cfg, cfg.validate()
}

// strictInt accepts only YAML integers; yaml.v3 would otherwise truncate 1.5.
type strictInt int64

func (i *strictInt) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return fmt.Errorf("line %d: expected an integer, got %q", node.Line, node.Value)
	}
	var v int64
	if err := node.Decode(&v); err != nil {
		return err
	}
	*i = strictInt(v)
	return nil
}

func parsePositiveDuration(name, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("config: %s: %w", name, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("config: %s must be positive", name)
	}
	return d, nil
}

func (c Config) validate() error {
	switch {
	case c.MaxFileBytes <= 0:
		return errors.New("config: max_file_bytes must be positive")
	case c.MaxRoomBytes <= 0:
		return errors.New("config: max_room_bytes must be positive")
	case c.MaxFileBytes > c.MaxRoomBytes:
		return errors.New("config: max_file_bytes must not exceed max_room_bytes")
	case c.OwnerOfflineTimeout < c.MemberGracePeriod:
		return errors.New("config: owner_offline_timeout must be >= member_grace_period")
	case (c.TLSCertFile == "") != (c.TLSKeyFile == ""):
		return errors.New("config: tls_cert_file and tls_key_file must be set together")
	}
	return nil
}

// PublicOrigin is the exact Origin header value browsers send for PublicURL.
func (c Config) PublicOrigin() string {
	u, _ := url.Parse(c.PublicURL)
	return u.Scheme + "://" + u.Host
}

// InviteURL is the page link that redeems a one-time invitation secret.
func (c Config) InviteURL(roomID, secret string) string {
	return c.PublicOrigin() + "/r/" + roomID + "#invite=" + secret
}

// SecureCookies reports whether cookies must carry the Secure attribute.
func (c Config) SecureCookies() bool {
	u, _ := url.Parse(c.PublicURL)
	return u.Scheme == "https"
}

// AllowsOrigin applies the same explicit allowlist to HTTP writes and WebSockets.
func (c Config) AllowsOrigin(origin string) bool {
	return origin == c.PublicOrigin() || slices.Contains(c.AllowedOrigins, origin)
}

// localIPs snapshots this machine's active addresses; arbitrary DNS names are never trusted.
func localIPs() []net.IP {
	var ips []net.IP
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if network, ok := addr.(*net.IPNet); ok && (network.IP.IsLoopback() || network.IP.IsGlobalUnicast()) {
				ips = append(ips, network.IP)
			}
		}
	}
	return ips
}

func (c *Config) setAddresses(ips []net.IP) {
	scheme := "http"
	if c.TLSCertFile != "" && c.TLSKeyFile != "" {
		scheme = "https"
	}
	port := strconv.Itoa(c.Port)
	origin := func(host string) string { return scheme + "://" + net.JoinHostPort(host, port) }
	c.ListenAddr = ":" + port
	c.PublicURL = origin("localhost")
	c.AllowedOrigins = []string{origin("localhost"), origin("127.0.0.1"), origin("::1")}
	for _, ip := range ips {
		value := origin(ip.String())
		if !slices.Contains(c.AllowedOrigins, value) {
			c.AllowedOrigins = append(c.AllowedOrigins, value)
		}
		// Prefer a private IPv4 address so invitations can be shared on the LAN.
		if ip.To4() != nil && ip.IsPrivate() && !ip.IsLoopback() && c.PublicURL == origin("localhost") {
			c.PublicURL = value
		}
	}
}
