package config

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	DatabaseURL    string
	JWTSecret      []byte
	TrustedProxies []netip.Prefix
	Port           string

	StorageType      string
	StorageLocalPath string

	StorageS3Bucket    string
	StorageS3Endpoint  string
	StorageS3Region    string
	StorageS3AccessKey string
	StorageS3SecretKey string

	UploadMaxRequestMB int
	UploadMaxFileMB    int
	UploadMaxFiles     int
	ImageMaxWidth      int
	ImageMaxHeight     int
	ImageMaxPixels     int
	ImageMaxConcurrent int

	ImageThumbWidth  int
	ImageMediumWidth int
	ImageFullWidth   int

	MigrationsPath string
}

func Load() (*Config, error) {
	godotenv.Load()

	cfg := &Config{
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		Port:               getEnvDefault("PORT", "8080"),
		StorageType:        getEnvDefault("STORAGE_TYPE", "local"),
		StorageLocalPath:   getEnvDefault("STORAGE_LOCAL_PATH", "./data/photos"),
		StorageS3Bucket:    os.Getenv("STORAGE_S3_BUCKET"),
		StorageS3Endpoint:  os.Getenv("STORAGE_S3_ENDPOINT"),
		StorageS3Region:    os.Getenv("STORAGE_S3_REGION"),
		StorageS3AccessKey: os.Getenv("STORAGE_S3_ACCESS_KEY"),
		StorageS3SecretKey: os.Getenv("STORAGE_S3_SECRET_KEY"),

		MigrationsPath: getEnvDefault("MIGRATIONS_PATH", "./migrations"),
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	secret, err := hex.DecodeString(os.Getenv("JWT_SECRET"))
	if err != nil || len(secret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET must contain at least 32 random bytes encoded as hex (openssl rand -hex 32)")
	}
	distinct := make(map[byte]bool)
	for _, b := range secret {
		distinct[b] = true
	}
	if len(distinct) < 16 {
		return nil, fmt.Errorf("JWT_SECRET is too repetitive, generate it with openssl rand -hex 32")
	}
	cfg.JWTSecret = secret

	if proxies := os.Getenv("TRUSTED_PROXY_CIDRS"); proxies != "" {
		for _, value := range strings.Split(proxies, ",") {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
			if err != nil || prefix.Bits() == 0 {
				return nil, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q", value)
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
		}
	}

	if err := cfg.loadImageLimits(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func getEnvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// Reject invalid limits instead of silently falling back or overflowing unit conversions.
func (c *Config) loadImageLimits() error {
	for _, setting := range []struct {
		name          string
		dst           *int
		fallback, max int
	}{
		{"UPLOAD_MAX_REQUEST_MB", &c.UploadMaxRequestMB, 50, 1024},
		{"UPLOAD_MAX_FILE_MB", &c.UploadMaxFileMB, 20, 1024},
		{"UPLOAD_MAX_FILES", &c.UploadMaxFiles, 5, 100},
		{"IMAGE_MAX_WIDTH", &c.ImageMaxWidth, 8000, 16383},
		{"IMAGE_MAX_HEIGHT", &c.ImageMaxHeight, 8000, 16383},
		{"IMAGE_MAX_PIXELS", &c.ImageMaxPixels, 24000000, 100000000},
		{"IMAGE_MAX_CONCURRENT", &c.ImageMaxConcurrent, 1, 64},
		{"IMAGE_THUMB_WIDTH", &c.ImageThumbWidth, 400, 16383},
		{"IMAGE_MEDIUM_WIDTH", &c.ImageMediumWidth, 1200, 16383},
		{"IMAGE_FULL_WIDTH", &c.ImageFullWidth, 2400, 16383},
	} {
		*setting.dst = setting.fallback
		if raw, ok := os.LookupEnv(setting.name); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > setting.max {
				return fmt.Errorf("%s must be an integer between 1 and %d", setting.name, setting.max)
			}
			*setting.dst = n
		}
	}
	if c.UploadMaxFileMB > c.UploadMaxRequestMB {
		return fmt.Errorf("UPLOAD_MAX_FILE_MB cannot exceed UPLOAD_MAX_REQUEST_MB")
	}
	return nil
}
