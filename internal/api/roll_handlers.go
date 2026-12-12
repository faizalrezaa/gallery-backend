package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"

	"github.com/NeoRecasata/film-gallery/backend/internal/models"
	slugpkg "github.com/NeoRecasata/film-gallery/backend/internal/slug"
)

func (s *Server) handleCreateRoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title       string     `json:"title"`
		Description *string    `json:"description"`
		Camera      *string    `json:"camera"`
		FilmStock   *string    `json:"film_stock"`
		Lens        *string    `json:"lens"`
		Location    *string    `json:"location"`
		ShotAt      *time.Time `json:"shot_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Title == "" {
		Error(w, http.StatusBadRequest, "title is required")
		return
	}

	rollSlug := slugpkg.Generate(req.Title, "roll")
	rollSlug, err := s.ensureUniqueSlug(r.Context(), "rolls", rollSlug)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to generate slug")
		return
	}

	var nextOrder int
	s.DB.QueryRow("SELECT COALESCE(MAX(sort_order), -1) + 1 FROM rolls").Scan(&nextOrder)

	var roll models.Roll
	err = s.DB.QueryRow(`
		INSERT INTO rolls (title, slug, description, camera, film_stock, lens, location, shot_at, sort_order)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, title, slug, description, camera, film_stock, lens, location, shot_at,
			published, cover_photo_id, sort_order, created_at, updated_at`,
		req.Title, rollSlug, req.Description, req.Camera, req.FilmStock, req.Lens,
		req.Location, req.ShotAt, nextOrder,
	).Scan(
		&roll.ID, &roll.Title, &roll.Slug, &roll.Description,
		&roll.Camera, &roll.FilmStock, &roll.Lens, &roll.Location, &roll.ShotAt,
		&roll.Published, &roll.CoverPhotoID, &roll.SortOrder, &roll.CreatedAt, &roll.UpdatedAt,
	)
	if err != nil {
		Error(w, http.StatusInternalServerError, "failed to create roll")
		return
	}

	JSON(w, http.StatusCreated, roll)
}

func (s *Server) handleListRolls(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(`
		SELECT r.id, r.title, r.slug, r.description, r.camera, r.film_stock, r.lens,
			r.location, r.shot_at, r.published, cp.id, r.sort_order,
			r.created_at, r.updated_at,
			COUNT(p.id) AS photo_count
		FROM rolls r
		LEFT JOIN photos p ON p.roll_id = r.id
		LEFT JOIN photos cp ON cp.id = r.cover_photo_id AND cp.roll_id=r.id
		GROUP BY r.id, cp.id
		ORDER BY r.sort_order ASC, r.created_at DESC`)
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	rolls := []models.Roll{}

	for rows.Next() {
		var roll models.Roll
		err := rows.Scan(
			&roll.ID, &roll.Title, &roll.Slug, &roll.Description,
			&roll.Camera, &roll.FilmStock, &roll.Lens, &roll.Location, &roll.ShotAt,
			&roll.Published, &roll.CoverPhotoID, &roll.SortOrder,
			&roll.CreatedAt, &roll.UpdatedAt,
			&roll.PhotoCount,
		)
		if err != nil {
			Error(w, http.StatusInternalServerError, "failed to scan roll")
			return
		}

		roll.CoverURL = coverURL(adminMedia, roll.CoverPhotoID)
		rolls = append(rolls, roll)
	}

	JSON(w, http.StatusOK, rolls)
}

func (s *Server) handleGetRoll(w http.ResponseWriter, r *http.Request) {
	rollID := chi.URLParam(r, "id")

	var roll models.Roll
	err := s.DB.QueryRow(`
		SELECT id, title, slug, description, camera, film_stock, lens, location, shot_at,
			published, cover_photo_id, sort_order, created_at, updated_at
		FROM rolls WHERE id = $1`, rollID,
	).Scan(
		&roll.ID, &roll.Title, &roll.Slug, &roll.Description,
		&roll.Camera, &roll.FilmStock, &roll.Lens, &roll.Location, &roll.ShotAt,
		&roll.Published, &roll.CoverPhotoID, &roll.SortOrder, &roll.CreatedAt, &roll.UpdatedAt,
	)
	if err != nil {
		Error(w, http.StatusNotFound, "roll not found")
		return
	}

	// Load all photos for this roll (including hidden)
	rows, err := s.DB.Query(`
		SELECT id, title, description, slug, film_stock, camera, lens, location, taken_at,
			roll_id, hidden, featured, variants, width, height, file_size, blur_hash,
			sort_order, created_at, updated_at
		FROM photos WHERE roll_id = $1
		ORDER BY sort_order ASC, created_at DESC`, rollID)
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	roll.Photos = []models.Photo{}

	for rows.Next() {
		var p models.Photo
		var variants models.PhotoVariants
		err := rows.Scan(
			&p.ID, &p.Title, &p.Description, &p.Slug,
			&p.FilmStock, &p.Camera, &p.Lens, &p.Location, &p.TakenAt,
			&p.RollID, &p.Hidden, &p.Featured, &variants, &p.Width, &p.Height,
			&p.FileSize, &p.BlurHash, &p.SortOrder, &p.CreatedAt, &p.UpdatedAt,
		)
		if err != nil {
			log.Printf("WARNING: failed to scan photo row in roll %s: %v", rollID, err)
			continue
		}
		p.URLs = variantURLs(adminMedia, p.ID, variants)
		roll.Photos = append(roll.Photos, p)
	}

	roll.PhotoCount = len(roll.Photos)
	JSON(w, http.StatusOK, roll)
}

func (s *Server) handleUpdateRoll(w http.ResponseWriter, r *http.Request) {
	rollID := chi.URLParam(r, "id")

	var req map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Build dynamic UPDATE query
	setClauses := []string{}
	args := []interface{}{}
	argIdx := 1

	fields := map[string]string{
		"title": "title", "slug": "slug", "description": "description",
		"camera": "camera", "film_stock": "film_stock", "lens": "lens",
		"location": "location",
	}

	for jsonKey, dbCol := range fields {
		if val, ok := req[jsonKey]; ok {
			setClauses = append(setClauses, fmt.Sprintf("%s = $%d", dbCol, argIdx))
			args = append(args, val)
			argIdx++
		}
	}

	if val, ok := req["published"]; ok {
		setClauses = append(setClauses, fmt.Sprintf("published = $%d", argIdx))
		args = append(args, val)
		argIdx++
	}

	coverCheck := ""
	if val, ok := req["cover_photo_id"]; ok {
		if val != nil {
			if id, ok := val.(string); !ok || !photoUUID.MatchString(id) {
				Error(w, 400, "invalid cover photo")
				return
			}
			coverCheck = fmt.Sprintf(` AND EXISTS (SELECT 1 FROM photos p WHERE p.id=$%d AND p.roll_id=rolls.id AND NOT p.hidden)`, argIdx)
		}
		setClauses = append(setClauses, fmt.Sprintf("cover_photo_id = $%d", argIdx))
		args = append(args, val)
		argIdx++
	}

	if val, ok := req["shot_at"]; ok {
		setClauses = append(setClauses, fmt.Sprintf("shot_at = $%d", argIdx))
		if val == nil {
			args = append(args, nil)
		} else {
			args = append(args, val)
		}
		argIdx++
	}

	if len(setClauses) == 0 {
		Error(w, http.StatusBadRequest, "no fields to update")
		return
	}

	args = append(args, rollID)
	query := fmt.Sprintf(
		`UPDATE rolls SET %s WHERE id = $%d%s
		RETURNING id, title, slug, description, camera, film_stock, lens, location, shot_at,
			published, cover_photo_id, sort_order, created_at, updated_at`,
		strings.Join(setClauses, ", "), argIdx, coverCheck,
	)

	var roll models.Roll
	err := s.DB.QueryRow(query, args...).Scan(
		&roll.ID, &roll.Title, &roll.Slug, &roll.Description,
		&roll.Camera, &roll.FilmStock, &roll.Lens, &roll.Location, &roll.ShotAt,
		&roll.Published, &roll.CoverPhotoID, &roll.SortOrder, &roll.CreatedAt, &roll.UpdatedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows && coverCheck != "" {
			Error(w, 400, "cover must be a visible photo in this roll")
			return
		}
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			Error(w, http.StatusConflict, "a roll with that slug already exists")
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			Error(w, http.StatusNotFound, "roll not found")
			return
		}
		Error(w, http.StatusInternalServerError, "failed to update roll")
		return
	}

	JSON(w, http.StatusOK, roll)
}

func (s *Server) handleReorderRollPhotos(w http.ResponseWriter, r *http.Request) {
	rollID := chi.URLParam(r, "id")

	// Verify roll exists
	var exists bool
	s.DB.QueryRow("SELECT EXISTS(SELECT 1 FROM rolls WHERE id = $1)", rollID).Scan(&exists)
	if !exists {
		Error(w, http.StatusNotFound, "roll not found")
		return
	}

	var req struct {
		Orders []struct {
			ID        string `json:"id"`
			SortOrder int    `json:"sort_order"`
		} `json:"orders"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return
	}

	tx, err := s.DB.Begin()
	if err != nil {
		Error(w, http.StatusInternalServerError, "database error")
		return
	}
	defer tx.Rollback()

	for _, o := range req.Orders {
		_, err := tx.Exec(
			"UPDATE photos SET sort_order = $1 WHERE id = $2 AND roll_id = $3",
			o.SortOrder, o.ID, rollID,
		)
		if err != nil {
			Error(w, http.StatusInternalServerError, "failed to update order")
			return
		}
	}

	if err := tx.Commit(); err != nil {
		Error(w, http.StatusInternalServerError, "failed to commit reorder")
		return
	}

	JSON(w, http.StatusOK, map[string]string{"status": "reordered"})
}
