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
	StorageS3Public    bool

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
		StorageS3Public:    os.Getenv("STORAGE_S3_PUBLIC") == "true",
		ImageThumbWidth:    getEnvInt("IMAGE_THUMB_WIDTH", 400),
		ImageMediumWidth:   getEnvInt("IMAGE_MEDIUM_WIDTH", 1200),
		ImageFullWidth:     getEnvInt("IMAGE_FULL_WIDTH", 2400),
		MigrationsPath:     getEnvDefault("MIGRATIONS_PATH", "./migrations"),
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

	return cfg, nil
}

func getEnvDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
