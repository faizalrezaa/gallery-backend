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

func TestImageLimits(t *testing.T) {
	var c Config
	if err := c.loadImageLimits(); err != nil {
		t.Fatal(err)
	}
	if c.UploadMaxRequestMB != 50 || c.UploadMaxFileMB != 20 || c.UploadMaxFiles != 5 || c.ImageMaxWidth != 8000 ||
		c.ImageMaxHeight != 8000 || c.ImageMaxPixels != 24000000 || c.ImageMaxConcurrent != 1 {
		t.Fatal("incorrect defaults")
	}
	for key, value := range map[string]string{"UPLOAD_MAX_REQUEST_MB": "19", "UPLOAD_MAX_FILE_MB": "51", "UPLOAD_MAX_FILES": "0", "IMAGE_MAX_WIDTH": "-1", "IMAGE_MAX_HEIGHT": "8000px", "IMAGE_MAX_PIXELS": "9999999999999999999999", "IMAGE_MAX_CONCURRENT": "0", "IMAGE_FULL_WIDTH": "0"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if c.loadImageLimits() == nil {
				t.Fatal("accepted invalid limit")
			}
		})
	}
	t.Setenv("IMAGE_MAX_CONCURRENT", "2")
	if err := c.loadImageLimits(); err != nil || c.ImageMaxConcurrent != 2 {
		t.Fatal("valid override rejected")
	}
}
