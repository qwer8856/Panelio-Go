ALTER TABLE panelio_media.libraries
    ADD COLUMN cover_url text NOT NULL DEFAULT '',
    ADD COLUMN cover_content bytea,
    ADD COLUMN cover_type text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.libraries ADD CONSTRAINT library_cover_size
    CHECK (octet_length(cover_content) <= 2097152 AND length(cover_url) <= 2048);
