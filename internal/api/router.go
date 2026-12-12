package api

import (
	"database/sql"
	"net/http"
	"sync/atomic"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/NeoRecasata/film-gallery/backend/internal/auth"
	"github.com/NeoRecasata/film-gallery/backend/internal/config"
	"github.com/NeoRecasata/film-gallery/backend/internal/media"
	"github.com/NeoRecasata/film-gallery/backend/internal/models"
	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

// Server holds all shared dependencies for HTTP handlers.
type Server struct {
	DB        *sql.DB
	Config    *config.Config
	Storage   storage.Storage
	JWT       *auth.JWTService
	Processor *media.Processor
	draining  atomic.Bool
}

// NewRouter builds the chi router with all middleware and route registrations.
func NewRouter(s *Server) http.Handler {
	r := chi.NewRouter()

	// Global middleware
	r.Use(s.logRequest)
	r.Use(chimiddleware.Recoverer)
	// go-chi/cors treats an empty allowlist as all origins.
	if len(s.Config.AllowedOrigins) > 0 {
		r.Use(cors.Handler(cors.Options{
			AllowedOrigins:   s.Config.AllowedOrigins,
			AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
			AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
			AllowCredentials: true,
			MaxAge:           300,
		}))
	}

	// Public routes
	r.Route("/api", func(r chi.Router) {
		r.Get("/media/{id}/{variant}", s.handlePublicMedia)
		r.Get("/health", s.handleHealth)
		r.Get("/ready", s.handleReady)
		r.Get("/photos", s.handleListPhotos)
		r.Get("/photos/{slug}", s.handleGetPhoto)
		r.Get("/collections", s.handleListCollections)
		r.Get("/collections/{slug}", s.handleGetCollection)
		r.Get("/rolls", s.handleListPublicRolls)
		r.Get("/rolls/{slug}", s.handleGetPublicRoll)
		r.Get("/site", s.handleGetSiteSettings)
	})

	// Auth routes
	r.Route("/api/auth", func(r chi.Router) {
		r.Post("/login", s.handleLogin)
		r.Post("/refresh", s.handleRefresh)
		r.Post("/logout", s.handleLogout)

		// Protected auth routes
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuth(s.JWT, s.DB))
			r.Post("/change-password", s.handleChangePassword)
		})
	})

	// Admin routes (protected)
	r.Route("/api/admin", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "private, no-store")
				next.ServeHTTP(w, r)
			})
		})
		r.Use(auth.RequireAuth(s.JWT, s.DB))
		r.Get("/media/{id}/{variant}", s.handleAdminMedia)

		// Stats
		r.Get("/stats", s.handleAdminStats)

		// Photos
		r.Get("/photos", s.handleAdminListPhotos)
		r.Patch("/photos/{id}", s.handleUpdatePhoto)
		r.Delete("/photos/{id}", s.handleDeletePhoto)

		// Rolls
		r.Post("/rolls", s.handleCreateRoll)
		r.Get("/rolls", s.handleListRolls)
		r.Get("/rolls/{id}", s.handleGetRoll)
		r.Patch("/rolls/{id}", s.handleUpdateRoll)
		r.Delete("/rolls/{id}", s.handleDeleteRoll)
		limit := s.limitUploads()
		r.With(limit).Post("/rolls/{id}/photos", s.handleUploadRollPhotos)
		if s.Config.StorageS3DirectUploads {
			r.Post("/rolls/{id}/uploads", s.handleInitiateUpload)
			r.With(limit).Post("/rolls/{id}/uploads/{uploadID}/complete", s.handleCompleteUpload)
		}
		r.Post("/rolls/{id}/photos/reorder", s.handleReorderRollPhotos)

		// Collections
		r.Get("/collections", s.handleListCollections)
		r.Post("/collections", s.handleCreateCollection)
		r.Get("/collections/{id}", s.handleGetAdminCollection)
		r.Patch("/collections/{id}", s.handleUpdateCollection)
		r.Delete("/collections/{id}", s.handleDeleteCollection)
		r.Put("/collections/{id}/photos", s.handleSetCollectionPhotos)

		// Site settings
		r.Get("/settings", s.handleGetSiteSettings)
		r.Patch("/settings", s.handleUpdateSiteSettings)
	})

	return r
}

// --- Public handlers ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	JSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Admin photo handlers ---

func (s *Server) handleAdminListPhotos(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`SELECT p.id, p.title, p.description, p.slug, p.film_stock, p.camera, p.lens,
		p.location, p.taken_at, p.roll_id, p.hidden, p.featured, p.variants, p.width, p.height,
		p.file_size, p.blur_hash, p.sort_order, p.created_at, p.updated_at,
		r.title AS roll_title
		FROM photos p
		JOIN rolls r ON r.id = p.roll_id
		ORDER BY p.created_at DESC`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	photos := []models.Photo{}

	for rows.Next() {
		var p models.Photo
		var variants models.PhotoVariants
		err := rows.Scan(
			&p.ID, &p.Title, &p.Description, &p.Slug,
			&p.FilmStock, &p.Camera, &p.Lens, &p.Location, &p.TakenAt,
			&p.RollID, &p.Hidden, &p.Featured, &variants, &p.Width, &p.Height,
			&p.FileSize, &p.BlurHash, &p.SortOrder, &p.CreatedAt, &p.UpdatedAt,
			&p.RollTitle,
		)
		if err != nil {
			Error(w, http.StatusInternalServerError, "failed to scan photo")
			return
		}

		p.URLs = variantURLs(adminMedia, p.ID, variants)

		photos = append(photos, p)
	}

	JSON(w, http.StatusOK, photosResponse{Data: photos})
}
