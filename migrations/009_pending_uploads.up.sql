-- Keep cleanup information even after logout, roll deletion or photo deletion.
-- A completed upload must never revert to pending when the photo is deleted.
CREATE TABLE pending_uploads (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL,
    session_id TEXT NOT NULL,
    roll_id UUID NOT NULL,
    filename TEXT NOT NULL,
    content_type TEXT NOT NULL,
    file_size BIGINT NOT NULL CHECK (file_size > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    claim_id UUID,
    claimed_until TIMESTAMPTZ,
    photo_id UUID,
    cleanup_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX pending_uploads_active ON pending_uploads (user_id, expires_at) WHERE photo_id IS NULL;
CREATE INDEX pending_uploads_cleanup ON pending_uploads (cleanup_at);
