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
	for _, y := range []string{"allowed_origins: []", "listen_addr: :8043"} {
		if _, err := Parse([]byte(y), t.TempDir()); err == nil {
			t.Errorf("removed field accepted: %s", y)
		}
	}
	c, err := Parse([]byte("port: 8043"), t.TempDir())
	if err != nil || !strings.HasSuffix(c.PublicURL, ":8043") || !c.AllowsOrigin("http://localhost:8043") {
		t.Fatalf("port-only config: %v %+v", err, c)
	}
}

func TestPublicURL(t *testing.T) {
	c, err := Parse([]byte("public_url: https://Share.Example:443/"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://share.example"
	if c.ListenAddr != ":8080" || c.TLSCertFile != "" || c.PublicOrigin() != origin || !c.SecureCookies() {
		t.Fatalf("public HTTPS URL behind an HTTP listener: %+v", c)
	}
	c.AllowedOrigins = append(c.AllowedOrigins, "http://192.168.101.103:8080")
	if got := c.InviteURL("http://192.168.101.103:8080", "room", "token"); got != origin+"/r/room#invite=token" {
		t.Fatalf("invite uses the wrong URL: %s", got)
	}
	if !c.AllowsOrigin(origin) || !c.AllowsOrigin("http://localhost:8080") || c.AllowsOrigin("https://other.example") {
		t.Fatal("expected the configured public origin and local access only")
	}
	for _, invalid := range []string{"", "share.example", "ftp://share.example", "https://", "https://user@share.example", "https://share.example/app", "https://share.example?x=1", "https://share.example/#x", "https://share.example:65536"} {
		if _, err := Parse([]byte("public_url: '"+invalid+"'"), t.TempDir()); err == nil {
			t.Errorf("accepted invalid public_url %q", invalid)
		}
	}
}

func TestInviteURLWithoutPublicURL(t *testing.T) {
	c := Default(t.TempDir())
	c.setAddresses([]net.IP{net.ParseIP("172.28.240.1"), net.ParseIP("192.168.101.103")})
	const fallback = "http://172.28.240.1:8080"
	const lan = "http://192.168.101.103:8080"
	const path = "/r/room#invite=token"
	for origin, want := range map[string]string{
		lan: lan,
		"":  fallback, "http://localhost:8080": fallback, "http://127.0.0.1:8080": fallback,
		"http://[::1]:8080": fallback, "https://other.example": fallback,
	} {
		if got := c.InviteURL(origin, "room", "token"); got != want+path {
			t.Errorf("origin %q: got %s, want %s", origin, got, want+path)
		}
	}
}
