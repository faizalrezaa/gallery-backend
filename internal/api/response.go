package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// JSON writes a JSON-encoded response with the given status code.
func JSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// Error writes a JSON error response with the given status code and message.
func Error(w http.ResponseWriter, status int, message string) {
	JSON(w, status, map[string]string{"error": message})
}

const (
	authJSONLimit = 8 << 10
	jsonLimit     = 1 << 20
)

// Read the entire bounded body before decoding. This also catches chunked
// bodies with an oversized suffix after an otherwise valid JSON value.
func readJSON(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if r.ContentLength > limit {
		Error(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		Error(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	if err != nil || json.Unmarshal(data, dst) != nil {
		Error(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}
