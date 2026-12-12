package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/lib/pq"

	"github.com/NeoRecasata/film-gallery/backend/internal/config"
)

const connectTimeout = 10 * time.Second

func connector(cfg *config.Config) (*pq.Connector, error) {
	// Inspect exactly the settings pq will use, including PG* environment
	// defaults and socket handling. Driver errors may contain the input DSN.
	opts, err := pq.NewConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, errors.New("invalid DATABASE_URL or PostgreSQL connection settings")
	}
	if cfg.Production && (opts.SSLMode != pq.SSLModeVerifyFull || opts.SSLRootCert == "") {
		return nil, errors.New("production PostgreSQL requires sslmode=verify-full and sslrootcert or PGSSLROOTCERT")
	}
	if opts.ConnectTimeout <= 0 || opts.ConnectTimeout > connectTimeout {
		opts.ConnectTimeout = connectTimeout
	}
	return pq.NewConnectorConfig(opts)
}

func Connect(cfg *config.Config) (*sql.DB, error) {
	driver, err := connector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(driver)
	db.SetMaxOpenConns(cfg.DBMaxOpen)
	db.SetMaxIdleConns(cfg.DBMaxIdle)
	db.SetConnMaxLifetime(cfg.DBMaxLifetime)
	db.SetConnMaxIdleTime(cfg.DBMaxIdleTime)
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, errors.New("PostgreSQL connection failed, check reachability, credentials and TLS settings")
	}
	return db, nil
}

func RunMigrations(db *sql.DB, migrationsPath string) error {
	// WithConnection owns just this borrowed connection. WithInstance.Close
	// would also shut down the application pool.
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("borrowing migration connection: %w", err)
	}
	driver, err := migratepg.WithConnection(ctx, conn, &migratepg.Config{})
	if err != nil {
		conn.Close()
		return fmt.Errorf("creating migration driver: %w", err)
	}
	m, err := migrate.NewWithDatabaseInstance("file://"+migrationsPath, "postgres", driver)
	if err != nil {
		driver.Close()
		return fmt.Errorf("creating migrator: %w", err)
	}
	defer m.Close()
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		return fmt.Errorf("running migrations: %w", err)
	}
	log.Println("Migrations complete")
	return nil
}
