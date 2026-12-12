package api

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

func (s *Server) handleDeletePhoto(w http.ResponseWriter, r *http.Request) {
	s.deleteMedia(w, r, "DELETE FROM photos WHERE id=$1")
}

func (s *Server) handleDeleteRoll(w http.ResponseWriter, r *http.Request) {
	s.deleteMedia(w, r, "DELETE FROM rolls WHERE id=$1")
}

func (s *Server) deleteMedia(w http.ResponseWriter, r *http.Request, query string) {
	// The photo deletion trigger queues keys in this same transaction.
	result, err := s.DB.ExecContext(r.Context(), query, chi.URLParam(r, "id"))
	if err != nil {
		Error(w, 500, "failed to delete media")
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		Error(w, 404, "not found")
		return
	}
	s.cleanupStorage()
	JSON(w, 200, map[string]string{"status": "deleted"})
}

func (s *Server) cleanupStorage() {
	// A disconnect must not cancel compensation. Unfinished jobs stay durable.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := storage.Cleanup(ctx, s.DB, s.Storage, 10); err != nil {
		log.Printf("storage cleanup: %v", err)
	}
}
