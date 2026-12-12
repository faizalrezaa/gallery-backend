package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/NeoRecasata/film-gallery/backend/internal/auth"
	"github.com/NeoRecasata/film-gallery/backend/internal/models"
	"github.com/NeoRecasata/film-gallery/backend/internal/storage"
)

const uploadTTL = 5 * time.Minute

type uploadSigner interface {
	PresignUpload(context.Context, string, string, int64, time.Duration) (string, error)
}

type uploadRequestData struct {
	Filename string `json:"filename"`
	Type     string `json:"content_type"`
	Size     int64  `json:"size"`
}

func (u uploadRequestData) validType() bool {
	if len(u.Filename) > 255 || strings.ContainsAny(u.Filename, "/\\\x00\r\n") {
		return false
	}
	switch strings.ToLower(filepath.Ext(u.Filename)) {
	case ".jpg", ".jpeg":
		return u.Type == "image/jpeg"
	case ".png":
		return u.Type == "image/png"
	}
	return false
}

func (s *Server) handleInitiateUpload(w http.ResponseWriter, r *http.Request) {
	var req uploadRequestData
	if !readJSON(w, r, &req, authJSONLimit) {
		return
	}
	if req.Size > int64(s.Config.UploadMaxFileMB)<<20 {
		Error(w, 413, "file too large")
		return
	}
	if req.Size <= 0 || !req.validType() {
		Error(w, 400, "expected a JPEG or PNG file")
		return
	}
	roll := chi.URLParam(r, "id")
	if !photoUUID.MatchString(roll) {
		Error(w, 404, "roll not found")
		return
	}
	user := auth.GetUser(r)
	if !s.allowAttempt(w, r, "upload:"+user.UserID, 120, time.Minute) {
		return
	}
	signer, ok := s.Storage.(uploadSigner)
	if !ok {
		Error(w, 503, "direct uploads unavailable")
		return
	}
	defer s.cleanupStorage()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// Serialize the per-user pending limit across instances. Release the
	// connection before credential lookup or signing.
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		Error(w, 500, "upload reservation failed")
		return
	}
	defer tx.Rollback()
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rolls WHERE id=$1)
		FROM users WHERE id=$2 FOR UPDATE`, roll, user.UserID).Scan(&exists)
	if err != nil {
		Error(w, 500, "roll lookup failed")
		return
	}
	if !exists {
		Error(w, 404, "roll not found")
		return
	}
	var id string
	var expires time.Time
	err = tx.QueryRowContext(ctx, `INSERT INTO pending_uploads
		(user_id,session_id,roll_id,filename,content_type,file_size,expires_at,cleanup_at)
		SELECT $1,$2,$3,$4,$5,$6,now()+$7*interval '1 second',now()+interval '1 hour'
		WHERE (SELECT count(*) FROM pending_uploads WHERE user_id=$1 AND photo_id IS NULL AND expires_at>now()) < $8
		RETURNING id,expires_at`, user.UserID, user.SessionID, roll, req.Filename, req.Type, req.Size, uploadTTL.Seconds(), s.Config.UploadMaxFiles).Scan(&id, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		w.Header().Set("Retry-After", "5")
		Error(w, 429, "too many pending uploads")
		return
	}
	if err != nil || tx.Commit() != nil {
		Error(w, 500, "upload reservation failed")
		return
	}
	url, err := signer.PresignUpload(ctx, id, req.Type, req.Size, uploadTTL)
	if err != nil {
		_, _ = s.DB.ExecContext(ctx, "DELETE FROM pending_uploads WHERE id=$1", id)
		Error(w, 503, "cannot sign upload")
		return
	}
	JSON(w, 201, map[string]any{"upload_id": id, "upload_url": url, "method": "PUT",
		"headers": map[string]string{"Content-Type": req.Type}, "expires_at": expires})
}

var errSessionRevoked = errors.New("session revoked")

type uploadClaim struct {
	id, token string
	user      *auth.ContextUser
	uploadRequestData
}

// The claim is an expiring lease, never a transaction around GET or decode.
// Lock the session again at commit so revocation during processing takes effect.
func (c *uploadClaim) finish(ctx context.Context, tx *sql.Tx, photoID string) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT true FROM auth_sessions s JOIN users u ON u.id=s.user_id
		WHERE s.id=$1 AND s.user_id=$2 AND u.token_version=$3 AND s.expires_at>clock_timestamp()
		FOR SHARE OF s,u`, c.user.SessionID, c.user.UserID, c.user.TokenVersion).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return errSessionRevoked
	}
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, `UPDATE pending_uploads SET photo_id=$3,claim_id=NULL,claimed_until=NULL
		WHERE id=$1 AND claim_id=$2 AND claimed_until>clock_timestamp() AND photo_id IS NULL
		RETURNING id`, c.id, c.token, photoID).Scan(&c.id)
}

func (s *Server) handleCompleteUpload(w http.ResponseWriter, r *http.Request) {
	roll := chi.URLParam(r, "id")
	c := uploadClaim{id: chi.URLParam(r, "uploadID"), user: auth.GetUser(r)}
	if !photoUUID.MatchString(roll) || !photoUUID.MatchString(c.id) {
		Error(w, 404, "upload not found")
		return
	}
	// Bind the authenticated completion to the browser's exact bytes even
	// when a provider offers no checksum header on a presigned PUT.
	var req struct {
		SHA256 string `json:"sha256"`
	}
	if !readJSON(w, r, &req, authJSONLimit) {
		return
	}
	digest, err := hex.DecodeString(req.SHA256)
	if err != nil || len(digest) != sha256.Size {
		Error(w, 400, "invalid upload digest")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5*time.Minute + responseTimeout))
	defer s.cleanupStorage()
	err = s.DB.QueryRowContext(ctx, `UPDATE pending_uploads SET claim_id=gen_random_uuid(),claimed_until=now()+interval '6 minutes'
		WHERE id=$1 AND user_id=$2 AND session_id=$3 AND roll_id=$4 AND expires_at>now()
		AND photo_id IS NULL AND (claimed_until IS NULL OR claimed_until<=now())
		AND EXISTS (SELECT 1 FROM rolls WHERE id=$4)
		RETURNING claim_id,filename,content_type,file_size`, c.id, c.user.UserID, c.user.SessionID, roll).Scan(&c.token, &c.Filename, &c.Type, &c.Size)
	if errors.Is(err, sql.ErrNoRows) {
		s.replayUpload(w, ctx, &c, roll)
		return
	}
	if err != nil {
		Error(w, 500, "upload lookup failed")
		return
	}
	terminal := false
	defer func() {
		// Retry transient storage failures with the same upload ID. Retire
		// invalid files immediately but keep the eventual cleanup record.
		recovery, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, releaseErr := s.DB.ExecContext(recovery, `UPDATE pending_uploads SET claim_id=NULL,claimed_until=NULL,
			expires_at=CASE WHEN $3 THEN now() ELSE expires_at END WHERE id=$1 AND claim_id=$2`, c.id, c.token, terminal)
		if releaseErr != nil {
			log.Printf("upload claim release failed for %s", c.id)
		}
		if terminal && s.Storage.Delete(recovery, storage.UploadKey(c.id)) != nil {
			log.Printf("temporary upload %s pending cleanup", c.id)
		}
	}()
	fail := func(message string) {
		terminal = true
		JSON(w, 201, map[string]any{"uploaded": []models.Photo{}, "failed": []failedUpload{{c.Filename, message}}})
	}
	if c.Size <= 0 || c.Size > int64(s.Config.UploadMaxFileMB)<<20 || !c.validType() {
		terminal = true
		Error(w, 413, "invalid upload limits")
		return
	}
	scratch, cleanup, err := uploadScratch()
	if err != nil {
		Error(w, 500, "cannot stage upload")
		return
	}
	defer cleanup()
	hash := sha256.New()
	readCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
	body, err := s.Storage.Get(readCtx, storage.UploadKey(c.id))
	if err != nil {
		stop()
		Error(w, 502, "cannot read uploaded file")
		return
	}
	n, err := io.Copy(io.MultiWriter(scratch, hash), io.LimitReader(body, c.Size+1))
	body.Close()
	stop()
	if err != nil {
		Error(w, 502, "upload read failed")
		return
	}
	if n != c.Size {
		terminal = true
		Error(w, 413, "upload size mismatch")
		return
	}
	if !bytes.Equal(hash.Sum(nil), digest) {
		fail("upload checksum mismatch")
		return
	}
	file := io.NewSectionReader(scratch, 0, n)
	image, err := s.Processor.Process(file, c.Filename)
	if err != nil {
		fail(err.Error())
		return
	}
	photo, err := s.storePhoto(ctx, roll, file, image, &c)
	if errors.Is(err, errSessionRevoked) {
		terminal = true
		Error(w, 401, "session expired")
		return
	}
	if err != nil {
		Error(w, 500, "failed to store photo")
		return
	}
	terminal = true
	uploadSuccess(w, 201, photo)
}

func uploadSuccess(w http.ResponseWriter, status int, photo *models.Photo) {
	JSON(w, status, map[string]any{"uploaded": []*models.Photo{photo}, "failed": []failedUpload{}})
}

func (s *Server) replayUpload(w http.ResponseWriter, ctx context.Context, c *uploadClaim, roll string) {
	var expired, processing bool
	var id sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT expires_at<=now(),coalesce(claimed_until>now(),false),photo_id FROM pending_uploads
		WHERE id=$1 AND user_id=$2 AND session_id=$3 AND roll_id=$4 AND EXISTS(SELECT 1 FROM rolls WHERE id=$4)`,
		c.id, c.user.UserID, c.user.SessionID, roll).Scan(&expired, &processing, &id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		Error(w, 404, "upload not found")
	case err != nil:
		Error(w, 500, "upload lookup failed")
	case id.Valid:
		var p models.Photo
		var variants models.PhotoVariants
		err = s.DB.QueryRowContext(ctx, `SELECT id,slug,roll_id,title,description,film_stock,camera,lens,location,taken_at,
			hidden,featured,width,height,file_size,blur_hash,sort_order,created_at,updated_at,variants
			FROM photos WHERE id=$1 AND roll_id=$2`, id.String, roll).Scan(&p.ID, &p.Slug, &p.RollID, &p.Title, &p.Description,
			&p.FilmStock, &p.Camera, &p.Lens, &p.Location, &p.TakenAt, &p.Hidden, &p.Featured, &p.Width, &p.Height, &p.FileSize,
			&p.BlurHash, &p.SortOrder, &p.CreatedAt, &p.UpdatedAt, &variants)
		if errors.Is(err, sql.ErrNoRows) {
			Error(w, 404, "photo not found")
		} else if err != nil {
			Error(w, 500, "photo lookup failed")
		} else {
			p.URLs = variantURLs(adminMedia, p.ID, variants)
			uploadSuccess(w, 200, &p)
		}
	case expired && !processing:
		Error(w, 410, "upload expired")
	default:
		Error(w, 409, "upload in progress")
	}
}
