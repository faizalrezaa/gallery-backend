package main

import (
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"syscall"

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
		if command != "bootstrap-admin" && command != "reset-password" {
			log.Fatal("Expected bootstrap-admin or reset-password")
		}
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
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	database, err := db.Connect(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer database.Close()

	if command != "reset-password" {
		if err := db.RunMigrations(database, cfg.MigrationsPath); err != nil {
			log.Fatalf("Failed to run migrations: %v", err)
		}
	}

	if command != "" {
		adminPassword(database, email, command == "bootstrap-admin")
		return
	}

	store, err := storage.New(cfg)
	if err != nil {
		log.Fatalf("Failed to initialize storage: %v", err)
	}

	jwtSvc := auth.NewJWTService(cfg.JWTSecret)
	processor := media.NewProcessor(cfg.ImageThumbWidth, cfg.ImageMediumWidth, cfg.ImageFullWidth)

	srv := &api.Server{
		DB:        database,
		Config:    cfg,
		Storage:   store,
		JWT:       jwtSvc,
		Processor: processor,
	}

	router := api.NewRouter(srv)

	log.Printf("Server starting on :%s", cfg.Port)
	if err := http.ListenAndServe(fmt.Sprintf(":%s", cfg.Port), router); err != nil {
		log.Fatal(err)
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
