package config

import (
	"os"
	"strings"
	"testing"
	"time"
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

func TestDeploymentConfig(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://db/gallery")
	t.Setenv("JWT_SECRET", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	t.Setenv("STORAGE_TYPE", "local")
	t.Setenv("CORS_ALLOWED_ORIGINS", "")
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".env", []byte("DB_MAX_OPEN_CONNS=bogus\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.Production || c.StorageType != "local" || len(c.AllowedOrigins) != 0 || c.DBMaxOpen != 10 || c.DBMaxIdle != 5 || c.DBMaxLifetime != 30*time.Minute || c.DBMaxIdleTime != 5*time.Minute {
		t.Fatal("wrong production defaults")
	}
	t.Setenv("STORAGE_TYPE", "s3")
	t.Setenv("STORAGE_S3_ENDPOINT", "https://store.example.org:8443/api")
	t.Setenv("STORAGE_S3_ACCESS_KEY", "synthetic")
	t.Setenv("STORAGE_S3_SECRET_KEY", "injected")
	t.Setenv("CORS_ALLOWED_ORIGINS", "https://a.example.org, https://b.example.org:8443")
	if c, err = Load(); err != nil || len(c.AllowedOrigins) != 2 || c.StorageS3SecretKey != "injected" {
		t.Fatalf("valid production settings: %v", err)
	}
	for key, invalid := range map[string][]string{
		"APP_ENV":              {"prodution"},
		"PORT":                 {"0", "65536"},
		"CORS_ALLOWED_ORIGINS": {"*", "https://*.example.org", "http://localhost:123", "https://x/path", "https://x?query", "null", "https://x:99999"},
		"STORAGE_S3_ENDPOINT":  {"http://insecure.example.org", "https://user:injected@store.example.org", "https://store.example.org?token=injected", "https:///missing"},
		"DB_MAX_OPEN_CONNS":    {"0", "-1", "x"}, "DB_MAX_IDLE_CONNS": {"-1", "11"},
		"DB_CONN_MAX_LIFETIME": {"0s", "1"}, "DB_CONN_MAX_IDLE_TIME": {"-1m"},
	} {
		for _, value := range invalid {
			t.Run(key, func(t *testing.T) {
				t.Setenv(key, value)
				if _, err := Load(); err == nil || strings.Contains(err.Error(), "injected") {
					t.Error("accepted bad configuration or leaked secret")
				}
			})
		}
	}
}

func TestDevelopmentBindsLoopback(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("DATABASE_URL", "test")
	t.Setenv("JWT_SECRET", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	t.Setenv("LISTEN_HOST", "")
	c, err := Load()
	if err != nil || c.Production || c.ListenHost != "127.0.0.1" {
		t.Fatalf("development defaults: %v", err)
	}
}

func TestDirectUploadsOptIn(t *testing.T) {
	c := Config{StorageType: "s3", ListenHost: "127.0.0.1", Port: "8080"}
	t.Setenv("STORAGE_S3_DIRECT_UPLOADS", "")
	if err := c.loadDeploymentSettings(); err != nil || c.StorageS3DirectUploads {
		t.Fatal("direct uploads enabled by default")
	}
	t.Setenv("STORAGE_S3_DIRECT_UPLOADS", "yes")
	if c.loadDeploymentSettings() == nil {
		t.Fatal("accepted invalid direct setting")
	}
	t.Setenv("STORAGE_S3_DIRECT_UPLOADS", "true")
	if err := c.loadDeploymentSettings(); err != nil || !c.StorageS3DirectUploads {
		t.Fatal("opt-in failed")
	}
	c.StorageType = "local"
	if c.loadDeploymentSettings() == nil {
		t.Fatal("direct local uploads allowed")
	}
}
