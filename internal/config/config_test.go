package config

import (
	"strings"
	"testing"
)

func TestAuthConfiguration(t *testing.T) {
	t.Setenv("DATABASE_URL", "test")
	t.Setenv("TRUSTED_PROXY_CIDRS", "")
	for _, weak := range []string{"", "dev-secret", "change-me-to-a-random-secret", strings.Repeat("ab", 32), strings.Repeat("x", 64), strings.Repeat("0123456789abcdef", 3)} {
		t.Setenv("JWT_SECRET", weak)
		if _, err := Load(); err == nil {
			t.Error("accepted weak secret")
		}
	}
	t.Setenv("JWT_SECRET", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	cfg, err := Load()
	if err != nil || len(cfg.JWTSecret) != 32 || len(cfg.TrustedProxies) != 0 {
		t.Fatalf("expected direct mode: %v", err)
	}
	t.Setenv("TRUSTED_PROXY_CIDRS", "10.1.1.0/24, 10.1.2.0/24")
	if cfg, err = Load(); err != nil || len(cfg.TrustedProxies) != 2 {
		t.Fatalf("expected two trusted networks: %v", err)
	}
	for _, invalid := range []string{"garbage", "0.0.0.0/0", "::/0"} {
		t.Setenv("TRUSTED_PROXY_CIDRS", invalid)
		if _, err := Load(); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}
