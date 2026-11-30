package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	c, err := Parse(nil, "/etc/ff")
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxFileBytes != 1_000_000_000 || c.MaxRoomBytes != 20_000_000_000 || c.MemberGracePeriod != 60*time.Second ||
		c.SweepRoomInterval != 10*time.Second || c.OwnerOfflineTimeout != 30*time.Minute || c.EmptyRetention != 7*24*time.Hour || c.DataDir != "/etc/ff/.data" || c.ListenAddr != ":8080" {
		t.Fatalf("defaults: %+v", c)
	}
	// The shipped default file parses to the same values.
	b, err := os.ReadFile("../../default.config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(b, "/etc/ff")
	if err != nil || !reflect.DeepEqual(d, c) {
		t.Fatalf("default.config.yaml: %v %+v", err, d)
	}
	// Fixed product rules are not configurable.
	if _, err := Parse([]byte("ban_duration: 2h\n"), "/x"); err == nil {
		t.Fatal("fixed rule accepted as config")
	}
}

func TestConfigValues(t *testing.T) {
	ok := map[string]func(Config) bool{
		"sweep_room_interval: 250ms":                         func(c Config) bool { return c.SweepRoomInterval == 250*time.Millisecond },
		"sweep_room_interval: 1m":                            func(c Config) bool { return c.SweepRoomInterval == time.Minute },
		"max_file_bytes: 5\nmax_room_bytes: 5":               func(c Config) bool { return c.MaxFileBytes == 5 && c.MaxRoomBytes == 5 },
		"member_grace_period: 2s\nowner_offline_timeout: 2s": func(c Config) bool { return c.OwnerOfflineTimeout == 2*time.Second },
		"data_dir: rel/dir":                                  func(c Config) bool { return c.DataDir == "/cfg/rel/dir" },
		"empty_retention_days: 1":                            func(c Config) bool { return c.EmptyRetention == 24*time.Hour },
		"port: 8043":                                         func(c Config) bool { return c.Port == 8043 && c.ListenAddr == ":8043" },
		"tls_cert_file: c.pem\ntls_key_file: k.pem":          func(c Config) bool { return c.TLSCertFile == "/cfg/c.pem" },
	}
	for y, check := range ok {
		c, err := Parse([]byte(y), "/cfg")
		if err != nil || !check(c) {
			t.Errorf("%q: %v %+v", y, err, c)
		}
	}
	bad := []string{
		"sweep_room_interval: 0s", "sweep_room_interval: -1s", "sweep_room_interval: abc", "sweep_room_interval: 10",
		"unknown_field: 1", "port: 0", "port: -1", "port: 65536", "port: 1.5", "port: \"8080\"", "allowed_origins: []", "listen_addr: :8080",
		"max_file_bytes: 0",
		"max_file_bytes: -1",
		"max_room_bytes: 0",
		"max_file_bytes: 11\nmax_room_bytes: 10",
		"member_grace_period: abc",
		"member_grace_period: 0s",
		"member_grace_period: -5s",
		"member_grace_period: 2m\nowner_offline_timeout: 1m",
		"empty_retention_days: 0",
		"empty_retention_days: 1.5",
		"empty_retention_days: 999999999999",
		`public_url: "ftp://x"`,
		`public_url: "http://x/path"`,
		`public_url: "http://u:p@x"`,
		`public_url: "http://x?q=1"`,
		`public_url: ""`,
		"tls_cert_file: c.pem",
		`data_dir: ""`,
		"max_file_bytes: [1]",
	}
	for _, y := range bad {
		if _, err := Parse([]byte(y), "/cfg"); err == nil {
			t.Errorf("accepted %q", y)
		}
	}
	// LoadConfig resolves data_dir against the config file's directory.
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	os.WriteFile(p, []byte("data_dir: ./d\n"), 0o600)
	c, err := Load(p)
	if err != nil || c.DataDir != filepath.Join(dir, "d") {
		t.Fatalf("LoadConfig: %v %s", err, c.DataDir)
	}
	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("missing config accepted")
	}
}
