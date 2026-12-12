package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"

	"github.com/NeoRecasata/film-gallery/backend/internal/media"
	"github.com/NeoRecasata/film-gallery/backend/internal/models"
)

// Admit requests before multipart parsing. Each request processes its files
// sequentially, so both scratch space and active decodes are bounded.
func (s *Server) limitUploads() func(http.Handler) http.Handler {
	slots := make(chan struct{}, s.Config.ImageMaxConcurrent)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
				next.ServeHTTP(w, r)
			default:
				w.Header().Set("Retry-After", "2")
				Error(w, 429, "image processor busy, retry shortly")
			}
		})
	}
}

func uploadScratch() (*os.File, func(), error) {
	f, err := os.CreateTemp("", "gallery-upload-*")
	if err != nil {
		return nil, nil, err
	}
	// Unlink immediately where supported, otherwise remove after close.
	removeOnClose := os.Remove(f.Name()) != nil
	return f, func() {
		f.Close()
		if removeOnClose {
			_ = os.Remove(f.Name())
		}
	}, nil
}

type uploadFile struct {
	name string
	data *io.SectionReader
}

var errUploadLimit = errors.New("upload limit exceeded")

// Spool one private scratch file and preflight all request limits before
// committing any photos. Section readers cannot cross multipart boundaries.
func (s *Server) readUploads(r *http.Request, scratch *os.File) ([]uploadFile, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	var files []uploadFile
	var offset int64
	maxBytes := int64(s.Config.UploadMaxFileMB) << 20
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if part.FormName() != "files" || part.FileName() == "" {
			return nil, errors.New("expected files")
		}
		if len(files) >= s.Config.UploadMaxFiles {
			return nil, errUploadLimit
		}
		n, err := io.Copy(scratch, io.LimitReader(part, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if n > maxBytes {
			return nil, errUploadLimit
		}
		files = append(files, uploadFile{part.FileName(), io.NewSectionReader(scratch, offset, n)})
		offset += n
	}
	// Include any epilogue in the request limit even with chunked encoding.
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("missing files")
	}
	return files, nil
}

type failedUpload struct {
	Filename string `json:"filename"`
	Error    string `json:"error"`
}

func (s *Server) handleUploadRollPhotos(w http.ResponseWriter, r *http.Request) {
	rollID := chi.URLParam(r, "id")
	maxBytes := int64(s.Config.UploadMaxRequestMB) << 20
	if r.ContentLength > maxBytes {
		Error(w, 413, "request too large")
		return
	}
	var exists bool
	if err := s.DB.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM rolls WHERE id=$1)", rollID).Scan(&exists); err != nil {
		Error(w, 500, "roll lookup failed")
		return
	}
	if !exists {
		Error(w, 404, "roll not found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	scratch, cleanup, err := uploadScratch()
	if err != nil {
		Error(w, 500, "cannot stage upload")
		return
	}
	defer cleanup()
	controller := http.NewResponseController(w)
	// Server write deadlines start when request headers have been read.
	// Reserve time for the multipart body, then renew for each sequential job.
	_ = controller.SetWriteDeadline(time.Now().Add(2*time.Minute + responseTimeout))
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	files, err := s.readUploads(r, scratch)
	if err != nil {
		// Keep a deadline while net/http discards any unread body.
		_ = controller.SetReadDeadline(time.Now().Add(responseTimeout))
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) || errors.Is(err, errUploadLimit) || errors.Is(err, multipart.ErrMessageTooLarge) {
			Error(w, 413, fmt.Sprintf("maximum %d files, %d MiB each, %d MiB per request", s.Config.UploadMaxFiles, s.Config.UploadMaxFileMB, s.Config.UploadMaxRequestMB))
		} else {
			Error(w, 400, "invalid multipart upload")
		}
		return
	}
	_ = controller.SetReadDeadline(time.Time{})
	uploaded := []models.Photo{}
	failed := []failedUpload{}
	defer s.cleanupStorage()
	for _, file := range files {
		if r.Context().Err() != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Now().Add(3 * time.Minute))
		processed, err := s.Processor.Process(file.data, file.name)
		if err != nil {
			failed = append(failed, failedUpload{file.name, err.Error()})
			continue
		}
		_ = controller.SetWriteDeadline(time.Now().Add(2*time.Minute + responseTimeout))
		photo, err := s.storePhoto(r.Context(), rollID, file.data, processed, nil)
		if err != nil {
			log.Printf("photo upload failed for roll %s", rollID)
			failed = append(failed, failedUpload{file.name, "failed to store photo"})
			continue
		}
		uploaded = append(uploaded, *photo)
	}
	JSON(w, http.StatusCreated, map[string]any{"uploaded": uploaded, "failed": failed})
}

func (s *Server) storePhoto(ctx context.Context, rollID string, file *io.SectionReader, image *media.Processed, claim *uploadClaim) (*models.Photo, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var id string
	if err := s.DB.QueryRowContext(ctx, "SELECT gen_random_uuid()").Scan(&id); err != nil {
		return nil, err
	}
	prefix := "photos/" + id + "/"
	original := prefix + "original" + image.Extension
	keys := []string{original}
	variants := models.PhotoVariants{}
	for name := range image.Variants {
		variants[name] = prefix + name + ".webp"
		keys = append(keys, variants[name])
	}

	// Reserve the keys durably. The two-minute storage deadline is well
	// inside the ten-minute crash recovery window. No connection is held
	// during the writes. Claim the reservation before publishing.
	_, err := s.DB.ExecContext(ctx, `INSERT INTO storage_cleanup (photo_id,object_keys,retry_at)
		VALUES ($1,$2,now()+interval '10 minutes')`, id, pq.Array(keys))
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			// A successful commit already removed the reservation, even
			// if its acknowledgement was lost.
			recovery, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, err := s.DB.ExecContext(recovery, "UPDATE storage_cleanup SET retry_at=now() WHERE photo_id=$1", id); err != nil {
				log.Printf("cleanup remains scheduled for photo %s", id)
			}
		}
	}()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err := s.Storage.Put(ctx, original, file); err != nil {
		return nil, err
	}
	for name, v := range image.Variants {
		if err := s.Storage.Put(ctx, variants[name], bytes.NewReader(v.Data)); err != nil {
			return nil, err
		}
	}

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "DELETE FROM storage_cleanup WHERE photo_id=$1 AND attempts=0 RETURNING photo_id", id).Scan(&id); err != nil {
		return nil, err
	}
	if claim != nil {
		if err := claim.finish(ctx, tx, id); err != nil {
			return nil, err
		}
	}
	var rollSlug string
	// Serialize numbering only after all object writes have completed.
	if err := tx.QueryRowContext(ctx, "SELECT slug FROM rolls WHERE id=$1 FOR UPDATE", rollID).Scan(&rollSlug); err != nil {
		return nil, err
	}
	var number, order int
	err = tx.QueryRowContext(ctx, "SELECT count(*)+1, coalesce(max(sort_order),-1)+1 FROM photos WHERE roll_id=$1", rollID).Scan(&number, &order)
	if err != nil {
		return nil, err
	}
	var photo models.Photo
	// Deletions can leave gaps. Bound collision retries even for sparse rolls.
	slug := fmt.Sprintf("%s-%d", rollSlug, number)
	for range 2 {
		err = tx.QueryRowContext(ctx, `
			INSERT INTO photos (id,slug,roll_id,original_key,variants,width,height,file_size,blur_hash,sort_order)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT (slug) DO NOTHING
			RETURNING id,slug,roll_id,width,height,file_size,blur_hash,sort_order,created_at,updated_at`,
			id, slug, rollID, original, variants, image.Width, image.Height, file.Size(), image.BlurHash, order).Scan(
			&photo.ID, &photo.Slug, &photo.RollID, &photo.Width, &photo.Height, &photo.FileSize, &photo.BlurHash, &photo.SortOrder, &photo.CreatedAt, &photo.UpdatedAt)
		if err != sql.ErrNoRows {
			break
		}
		slug += "-" + id[:8]
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	photo.URLs = variantURLs(adminMedia, id, variants)
	return &photo, nil
}
