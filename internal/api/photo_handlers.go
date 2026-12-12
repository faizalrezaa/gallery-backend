package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/NeoRecasata/film-gallery/backend/internal/models"
)

func (s *Server) ensureUniqueSlug(ctx context.Context, table, base string) (string, error) {
	candidate := base
	for i := 2; ; i++ {
		var exists bool
		err := s.DB.QueryRowContext(ctx,
			fmt.Sprintf("SELECT EXISTS(SELECT 1 FROM %s WHERE slug = $1)", table),
			candidate,
		).Scan(&exists)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}

func (s *Server) handleUpdatePhoto(w http.ResponseWriter, r *http.Request) {
	photoID := chi.URLParam(r, "id")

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
		"title": "title", "description": "description",
		"film_stock": "film_stock", "camera": "camera", "lens": "lens",
		"location": "location",
	}

	for jsonKey, dbCol := range fields {
		if val, ok := req[jsonKey]; ok {
			setClauses = append(setClauses, fmt.Sprintf("%s = $%d", dbCol, argIdx))
			args = append(args, val)
			argIdx++
		}
	}

	if val, ok := req["hidden"]; ok {
		setClauses = append(setClauses, fmt.Sprintf("hidden = $%d", argIdx))
		args = append(args, val)
		argIdx++
	}

	if val, ok := req["featured"]; ok {
		setClauses = append(setClauses, fmt.Sprintf("featured = $%d", argIdx))
		args = append(args, val)
		argIdx++
	}

	if val, ok := req["taken_at"]; ok {
		setClauses = append(setClauses, fmt.Sprintf("taken_at = $%d", argIdx))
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

	args = append(args, photoID)
	query := fmt.Sprintf(
		"UPDATE photos SET %s WHERE id = $%d RETURNING id, title, description, slug, film_stock, camera, lens, location, taken_at, roll_id, hidden, featured, width, height, file_size, blur_hash, sort_order, created_at, updated_at, variants",
		strings.Join(setClauses, ", "), argIdx,
	)

	var photo models.Photo
	var variants models.PhotoVariants
	err := s.DB.QueryRow(query, args...).Scan(
		&photo.ID, &photo.Title, &photo.Description, &photo.Slug,
		&photo.FilmStock, &photo.Camera, &photo.Lens, &photo.Location, &photo.TakenAt,
		&photo.RollID, &photo.Hidden, &photo.Featured, &photo.Width, &photo.Height,
		&photo.FileSize, &photo.BlurHash, &photo.SortOrder, &photo.CreatedAt, &photo.UpdatedAt, &variants,
	)
	if err != nil {
		Error(w, http.StatusNotFound, "photo not found")
		return
	}

	// Populate URLs
	photo.URLs = variantURLs(adminMedia, photo.ID, variants)

	JSON(w, http.StatusOK, photo)
}
