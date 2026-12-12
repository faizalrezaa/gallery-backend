package api

import (
	"context"
	"database/sql"
	"io"
	"log"
	"net/http"
	"path"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/NeoRecasata/film-gallery/backend/internal/models"
)

const (
	publicMedia = "/api/media/"
	adminMedia  = "/api/admin/media/"
)

var photoUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func isVariant(name string) bool { return name == "thumb" || name == "medium" || name == "full" }

// Keep public URL generation independent of private delivery and storage keys.
func variantURLs(base, id string, variants models.PhotoVariants) map[string]string {
	urls := make(map[string]string)
	for name, key := range variants {
		if isVariant(name) && validPhotoKey(id, name, key) {
			urls[name] = base + id + "/" + name
		}
	}
	return urls
}

func coverURL(base string, id *string) *string {
	if id == nil {
		return nil
	}
	url := base + *id + "/thumb"
	return &url
}

func (s *Server) handlePublicMedia(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	s.serveMedia(w, r, false)
}

func (s *Server) handleAdminMedia(w http.ResponseWriter, r *http.Request) {
	s.serveMedia(w, r, true)
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request, admin bool) {
	id, name := chi.URLParam(r, "id"), chi.URLParam(r, "variant")
	if !photoUUID.MatchString(id) || !(isVariant(name) || (admin && name == "original")) {
		http.NotFound(w, r)
		return
	}
	query := `SELECT p.original_key, p.variants FROM photos p JOIN rolls r ON r.id=p.roll_id WHERE p.id=$1`
	if !admin {
		query += " AND r.published AND NOT p.hidden"
	}
	var original string
	var variants models.PhotoVariants
	err := s.DB.QueryRowContext(r.Context(), query, id).Scan(&original, &variants)
	if err == sql.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		Error(w, 500, "media lookup failed")
		return
	}

	key := variants[name]
	if name == "original" {
		key = original
	}
	if !validPhotoKey(id, name, key) {
		http.NotFound(w, r)
		return
	}
	// Bound a stalled storage read as well as a slow client. Progress extends
	// both deadlines so the transfer may outlive the standard response limit.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	idle := time.AfterFunc(responseTimeout, cancel)
	defer idle.Stop()
	body, err := s.Storage.Get(ctx, key)
	if err != nil {
		log.Printf("media read failed for photo %s (%s)", id, name)
		http.NotFound(w, r)
		return
	}
	defer body.Close()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if name == "original" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+path.Ext(key)+`"`)
	} else {
		w.Header().Set("Content-Type", "image/webp")
	}
	stream := &streamWriter{w, http.NewResponseController(w), idle}
	if _, err := io.Copy(stream, body); err != nil {
		log.Printf("media stream interrupted for photo %s (%s)", id, name)
		panic(http.ErrAbortHandler)
	}
}

// Even malformed metadata must never turn a variant into an original or
// reference another photo. Retain the legacy TIFF original extensions.
func validPhotoKey(id, name, key string) bool {
	prefix := "photos/" + id + "/"
	if name == "original" {
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".tif", ".tiff"} {
			if key == prefix+"original"+ext {
				return true
			}
		}
		return false
	}
	return isVariant(name) && key == prefix+name+".webp"
}

type streamWriter struct {
	dst        io.Writer
	controller *http.ResponseController
	idle       *time.Timer
}

func (w *streamWriter) Write(p []byte) (int, error) {
	_ = w.controller.SetWriteDeadline(time.Now().Add(responseTimeout))
	n, err := w.dst.Write(p)
	if n > 0 {
		w.idle.Reset(responseTimeout)
		_ = w.controller.SetWriteDeadline(time.Now().Add(responseTimeout))
	}
	return n, err
}
