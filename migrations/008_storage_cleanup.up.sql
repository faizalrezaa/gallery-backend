-- One durable record per photo. There is deliberately no foreign key:
-- this record must survive a failed insert or a cascading delete.
CREATE TABLE storage_cleanup (
    photo_id UUID PRIMARY KEY,
    object_keys TEXT[] NOT NULL,
    retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX storage_cleanup_due ON storage_cleanup (retry_at);

-- Capture exactly the records deleted, including concurrent roll cascades.
CREATE FUNCTION queue_deleted_photo() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO storage_cleanup (photo_id, object_keys)
    VALUES (OLD.id, ARRAY[OLD.original_key] || ARRAY(
        SELECT value FROM jsonb_each_text(OLD.variants)
    ));
    RETURN OLD;
END;
$$;

CREATE TRIGGER queue_deleted_photo AFTER DELETE ON photos
    FOR EACH ROW EXECUTE FUNCTION queue_deleted_photo();
