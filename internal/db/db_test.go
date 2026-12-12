package db

import (
	"crypto/rand"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

func TestProductionPostgresPolicy(t *testing.T) {
	t.Setenv("PGSSLROOTCERT", "")
	t.Setenv("PGSSLMODE", "require")
	const base = "postgres://example:synthetic@db.example.org/gallery?"
	for _, query := range []string{"", "sslmode=disable", "sslmode=require", "sslmode=verify-ca&sslrootcert=ca.crt", "sslmode=verify-full", "sslmode=invalid-synthetic"} {
		_, err := connector(&config.Config{Production: true, DatabaseURL: base + query})
		if err == nil || strings.Contains(err.Error(), "synthetic") {
			t.Errorf("unsafe or unredacted PostgreSQL configuration for %s", query)
		}
	}
	if _, err := connector(&config.Config{Production: true, DatabaseURL: "host=/tmp sslmode=verify-full sslrootcert=ca.crt"}); err == nil {
		t.Fatal("production accepted a socket connection without TLS")
	}
	t.Setenv("PGSSLROOTCERT", "/etc/gallery/ca.pem")
	if _, err := connector(&config.Config{Production: true, DatabaseURL: base + "sslmode=verify-full"}); err != nil {
		t.Fatal(err)
	}
	if _, err := connector(&config.Config{DatabaseURL: base + "sslmode=disable"}); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationReleasesConnection(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	cfg := config.Config{DatabaseURL: dsn, Production: u.Query().Get("sslmode") == "verify-full",
		DBMaxOpen: 1, DBMaxIdle: 1, DBMaxLifetime: time.Minute, DBMaxIdleTime: time.Minute}
	admin, err := Connect(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "pool_test_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec("DROP SCHEMA " + schema + " CASCADE")
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	cfg.DatabaseURL = u.String()
	pool, err := Connect(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, path := range []string{"../../migrations", "../../migrations", "missing-source"} {
		if err := RunMigrations(pool, path); (err != nil) != (path == "missing-source") {
			t.Fatalf("migrations: %v", err)
		}
		if stats := pool.Stats(); stats.MaxOpenConnections != 1 || stats.InUse != 0 {
			t.Fatalf("pool not released: %+v", stats)
		}
		if err := pool.Ping(); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.Production {
		q.Set("sslrootcert", "/dev/null")
		u.RawQuery = q.Encode()
		cfg.DatabaseURL = u.String()
		if unsafe, err := Connect(&cfg); err == nil {
			unsafe.Close()
			t.Fatal("connected with an invalid CA")
		}
	}
}
