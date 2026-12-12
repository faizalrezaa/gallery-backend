package storage

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"path"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Cleanup processes a bounded batch synchronously. Each transaction owns
// one record so a slow delete doesn't hold locks on the rest of the batch.
func Cleanup(ctx context.Context, db *sql.DB, store Storage, limit int) error {
	var failed int
	for range limit {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < time.Second {
			break
		}
		jobCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		retry, err := cleanupOne(jobCtx, db, store)
		cancel()
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return err
		}
		if retry {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d storage cleanup jobs pending retry", failed)
	}
	return cleanupUploads(ctx, db, store, limit)
}

func cleanupOne(ctx context.Context, db *sql.DB, store Storage) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var id string
	var keys []string
	err = tx.QueryRowContext(ctx, `
		SELECT photo_id, object_keys FROM storage_cleanup
		WHERE retry_at <= now()
		ORDER BY retry_at LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&id, pq.Array(&keys))
	if err != nil {
		return false, err
	}

	// Check again after acquiring the lock, using a fresh statement snapshot.
	var live bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM photos WHERE id=$1)", id).Scan(&live)
	if err != nil {
		return false, err
	}
	var remaining []string
	if !live {
		// Leave time in the transaction to persist backoff on a storage timeout.
		deadline, _ := ctx.Deadline()
		deleteCtx, cancel := context.WithDeadline(ctx, deadline.Add(-time.Second))
		defer cancel()
		for _, key := range keys {
			// A corrupt record must never delete a different photo's files.
			if path.Dir(key) != "photos/"+id || path.Clean(key) != key || strings.Contains(key, "\\") {
				log.Printf("refusing invalid cleanup key for photo %s", id)
				remaining = append(remaining, key)
				continue
			}
			if err := store.Delete(deleteCtx, key); err != nil {
				log.Printf("storage deletion failed for photo %s", id)
				remaining = append(remaining, key)
			}
		}
	}
	if len(remaining) == 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM storage_cleanup WHERE photo_id=$1", id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE storage_cleanup SET object_keys=$2, attempts=attempts+1,
			retry_at=now()+interval '1 minute' * (1 << least(attempts,6))
			WHERE photo_id=$1`, id, pq.Array(remaining))
	}
	if err != nil {
		return false, err
	}
	return len(remaining) > 0, tx.Commit()
}

// Keep a record past URL expiry even after the initial deletion. PUT URLs
// can be replayed. Claim a bounded retry window before contacting storage.
func cleanupUploads(ctx context.Context, db *sql.DB, store Storage, limit int) error {
	for range limit {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < time.Second {
			break
		}
		var id string
		err := db.QueryRowContext(ctx, `
			UPDATE pending_uploads SET cleanup_at=now()+interval '1 minute'
			WHERE id=(SELECT id FROM pending_uploads
				WHERE cleanup_at <= now() AND expires_at <= now()
				  AND (claimed_until IS NULL OR claimed_until <= now())
				ORDER BY cleanup_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id`).Scan(&id)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		deleteCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = store.Delete(deleteCtx, UploadKey(id))
		cancel()
		if err != nil {
			return fmt.Errorf("temporary upload %s pending deletion", id)
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM pending_uploads WHERE id=$1", id); err != nil {
			return err
		}
	}
	return nil
}
