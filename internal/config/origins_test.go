package config

import (
	"net"
	"strings"
	"testing"
)

func TestPortDerivesOrigins(t *testing.T) {
	c := Default(t.TempDir())
	c.Port = 8043
	c.setAddresses([]net.IP{net.ParseIP("192.168.100.141"), net.ParseIP("2001:db8::1")})
	if c.ListenAddr != ":8043" || c.PublicURL != "http://192.168.100.141:8043" {
		t.Fatalf("addresses: %+v", c)
	}
	for _, origin := range []string{"http://localhost:8043", "http://127.0.0.1:8043", "http://[::1]:8043", "http://192.168.100.141:8043", "http://[2001:db8::1]:8043"} {
		if !c.AllowsOrigin(origin) {
			t.Errorf("rejected %s", origin)
		}
	}
	for _, origin := range []string{"", "null", "https://evil.example", "http://localhost:8080", "http://localhost:8043.evil.example", "http://192.168.100.142:8043"} {
		if c.AllowsOrigin(origin) {
			t.Errorf("accepted %q", origin)
		}
	}
	c.TLSCertFile, c.TLSKeyFile = "cert", "key"
	c.setAddresses(nil)
	if !c.SecureCookies() || !c.AllowsOrigin("https://localhost:8043") || c.AllowsOrigin("http://localhost:8043") {
		t.Fatal("TLS origins must require HTTPS")
	}
	for _, y := range []string{"public_url: http://localhost:8043", "allowed_origins: []", "listen_addr: :8043"} {
		if _, err := Parse([]byte(y), t.TempDir()); err == nil {
			t.Errorf("removed field accepted: %s", y)
		}
	}
	c, err := Parse([]byte("port: 8043"), t.TempDir())
	if err != nil || !strings.HasSuffix(c.PublicURL, ":8043") || !c.AllowsOrigin("http://localhost:8043") {
		t.Fatalf("port-only config: %v %+v", err, c)
	}
}
