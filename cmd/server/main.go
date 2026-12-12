package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/mail"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/NeoRecasata/film-gallery/backend/internal/api"
	"github.com/NeoRecasata/film-gallery/backend/internal/auth"
	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	"github.com/NeoRecasata/film-gallery/backend/internal/db"
	"github.com/NeoRecasata/film-gallery/backend/internal/media"
	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

func main() {
	var command, email string
	if len(os.Args) > 1 {
		command = os.Args[1]
		switch command {
		case "cleanup-storage":
			if len(os.Args) != 2 {
				log.Fatal("Usage: server cleanup-storage")
			}
		case "bootstrap-admin", "reset-password":
			if len(os.Args) != 3 || !strings.HasPrefix(os.Args[2], "--email=") {
				log.Fatalf("Usage: server %s --email=user@example.com", command)
			}
			email = strings.TrimSpace(strings.TrimPrefix(os.Args[2], "--email="))
			if email == "" {
				log.Fatal("Email is required")
			}
			if command == "bootstrap-admin" {
				address, err := mail.ParseAddress(email)
				if err != nil || address.Address != email {
					log.Fatal("Invalid email address")
				}
			}
		default:
			log.Fatal("Expected bootstrap-admin, reset-password or cleanup-storage")
		}
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	database, err := db.Connect(cfg)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer database.Close()

	if command != "reset-password" {
		if err := db.RunMigrations(database, cfg.MigrationsPath); err != nil {
			log.Fatalf("Failed to run migrations: %v", err)
		}
	}

	if command == "bootstrap-admin" || command == "reset-password" {
		adminPassword(database, email, command == "bootstrap-admin")
		return
	}

	store, err := storage.New(cfg)
	if err != nil {
		log.Fatalf("Failed to initialize storage: %v", err)
	}

	if command == "cleanup-storage" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := storage.Cleanup(ctx, database, store, 100); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Storage cleanup batch complete.")
		return
	}
	jwtSvc := auth.NewJWTService(cfg.JWTSecret)
	processor := media.NewProcessor(cfg)

	srv := &api.Server{
		DB:        database,
		Config:    cfg,
		Storage:   store,
		JWT:       jwtSvc,
		Processor: processor,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := srv.HTTPServer()
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.Fatalf("Cannot listen: %v", err)
	}
	log.Printf("Server listening on %s", listener.Addr())
	if err := serve(ctx, server, listener, srv.BeginDrain); err != nil {
		log.Printf("Server stopped: %v", err)
		database.Close()
		os.Exit(1)
	}
}

func adminPassword(database *sql.DB, email string, bootstrap bool) {
	fmt.Print("New password: ")
	passwordBytes, err := term.ReadPassword(int(syscall.Stdin))
	fmt.Println() // newline after hidden input
	if err != nil {
		log.Fatalf("Failed to read password: %v", err)
	}
	if err := auth.ValidatePassword(string(passwordBytes)); err != nil {
		log.Fatal(err)
	}

	hash, err := bcrypt.GenerateFromPassword(passwordBytes, bcrypt.DefaultCost)
	if err != nil {
		log.Fatalf("Failed to hash password: %v", err)
	}

	if bootstrap {
		if err := auth.BootstrapAdmin(database, email, string(hash)); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Administrator created.")
		return
	}

	if err := auth.ResetPassword(database, email, string(hash)); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Password reset successfully. All sessions have been invalidated.")
}

// Keep the database open while accepted requests finish. The signal context
// controls the listener lifecycle only, not individual requests.
func serve(ctx context.Context, server *http.Server, listener net.Listener, beginDrain func()) error {
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		beginDrain()
		log.Print("Draining requests")
		drain, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}
