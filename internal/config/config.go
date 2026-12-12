package config

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Production     bool
	ListenHost     string
	AllowedOrigins []string
	DBMaxOpen      int
	DBMaxIdle      int
	DBMaxLifetime  time.Duration
	DBMaxIdleTime  time.Duration
	DatabaseURL    string
	JWTSecret      []byte
	TrustedProxies []netip.Prefix
	Port           string

	StorageType      string
	StorageLocalPath string

	StorageS3DirectUploads bool
	StorageS3Bucket        string
	StorageS3Endpoint      string
	StorageS3Region        string
	StorageS3AccessKey     string
	StorageS3SecretKey     string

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
	// Production mode must come from the process, before any file is read.
	mode := getEnvDefault("APP_ENV", "development")
	host := "127.0.0.1"
	switch mode {
	case "development":
		_ = godotenv.Load()
		if getEnvDefault("APP_ENV", "development") != mode {
			return nil, fmt.Errorf("set APP_ENV in the process environment, outside .env")
		}
	case "production":
		host = "0.0.0.0"
	default:
		return nil, fmt.Errorf("APP_ENV must be development or production")
	}

	cfg := &Config{
		Production:         mode == "production",
		ListenHost:         getEnvDefault("LISTEN_HOST", host),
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
				return nil, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry")
			}
			cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
		}
	}

	if err := cfg.loadDeploymentSettings(); err != nil {
		return nil, err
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

// Validate origins and endpoint URLs without including any user input in errors.
func validHTTPURL(raw string, production, origin bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "*?#") ||
		strings.HasSuffix(u.Host, ":") || (origin && u.Path != "") {
		return false
	}
	if u.Port() != "" {
		if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
			return false
		}
	}
	return u.Scheme == "https" || (!production && u.Scheme == "http")
}

func (c *Config) loadDeploymentSettings() error {
	if _, err := netip.ParseAddr(c.ListenHost); err != nil {
		return fmt.Errorf("LISTEN_HOST must be an IP address")
	}
	if port, err := strconv.ParseUint(c.Port, 10, 16); err != nil || port == 0 {
		return fmt.Errorf("PORT must be between 1 and 65535")
	}

	origins, configured := os.LookupEnv("CORS_ALLOWED_ORIGINS")
	if !configured && !c.Production {
		origins = "http://localhost:5173,http://localhost:3000"
	}
	if origins != "" {
		for _, entry := range strings.Split(origins, ",") {
			origin := strings.TrimSpace(entry)
			if !validHTTPURL(origin, c.Production, true) {
				return fmt.Errorf("CORS_ALLOWED_ORIGINS must contain exact origins, HTTPS only in production")
			}
			c.AllowedOrigins = append(c.AllowedOrigins, origin)
		}
	}
	switch getEnvDefault("STORAGE_S3_DIRECT_UPLOADS", "false") {
	case "true":
		if c.StorageType != "s3" {
			return fmt.Errorf("direct uploads require STORAGE_TYPE=s3")
		}
		c.StorageS3DirectUploads = true
	case "false":
		c.StorageS3DirectUploads = false
	default:
		return fmt.Errorf("STORAGE_S3_DIRECT_UPLOADS must be true or false")
	}
	if c.StorageType == "s3" {
		if err := c.ValidateStorageEndpoint(c.StorageS3Endpoint); err != nil {
			return err
		}
	}

	var err error
	c.DBMaxOpen, err = strconv.Atoi(getEnvDefault("DB_MAX_OPEN_CONNS", "10"))
	if err != nil || c.DBMaxOpen < 1 {
		return fmt.Errorf("DB_MAX_OPEN_CONNS must be positive")
	}
	c.DBMaxIdle, err = strconv.Atoi(getEnvDefault("DB_MAX_IDLE_CONNS", "5"))
	if err != nil || c.DBMaxIdle < 0 || c.DBMaxIdle > c.DBMaxOpen {
		return fmt.Errorf("DB_MAX_IDLE_CONNS must be between zero and DB_MAX_OPEN_CONNS")
	}
	c.DBMaxLifetime, err = time.ParseDuration(getEnvDefault("DB_CONN_MAX_LIFETIME", "30m"))
	if err != nil || c.DBMaxLifetime <= 0 {
		return fmt.Errorf("DB_CONN_MAX_LIFETIME must be a positive duration")
	}
	c.DBMaxIdleTime, err = time.ParseDuration(getEnvDefault("DB_CONN_MAX_IDLE_TIME", "5m"))
	if err != nil || c.DBMaxIdleTime <= 0 {
		return fmt.Errorf("DB_CONN_MAX_IDLE_TIME must be a positive duration")
	}
	return nil
}

// ValidateStorageEndpoint applies the same policy to application and SDK overrides.
func (c *Config) ValidateStorageEndpoint(endpoint string) error {
	if endpoint != "" && !validHTTPURL(endpoint, c.Production, false) {
		return fmt.Errorf("invalid S3 endpoint, use HTTPS in production without user info, query or fragment")
	}
	return nil
}
