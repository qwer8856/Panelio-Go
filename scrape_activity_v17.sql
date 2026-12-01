ALTER TABLE panelio_media.strm_exports ADD COLUMN stored_in_database boolean NOT NULL DEFAULT false;
UPDATE panelio_media.strm_exports SET stored_in_database=true WHERE job_id IS NOT NULL;

CREATE TABLE panelio_media.scrape_job_items (
    server_id bigint NOT NULL,
    job_id bigint NOT NULL,
    item_id bigint NOT NULL,
    filename text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','completed','review','skipped','failed')),
    phase text NOT NULL DEFAULT 'waiting',
    provider text NOT NULL DEFAULT '',
    error_code text NOT NULL DEFAULT '',
    matched_title text NOT NULL DEFAULT '',
    attempt integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,job_id,item_id),
    FOREIGN KEY(server_id,job_id) REFERENCES panelio_media.catalog_jobs(server_id,id) ON DELETE CASCADE
);
CREATE INDEX scrape_job_items_status_idx ON panelio_media.scrape_job_items(server_id,job_id,status,item_id DESC);
CREATE TABLE panelio_media.catalog_job_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL,
    job_id bigint NOT NULL,
    item_id bigint,
    filename text NOT NULL DEFAULT '',
    phase text NOT NULL,
    provider text NOT NULL DEFAULT '',
    code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(server_id,job_id) REFERENCES panelio_media.catalog_jobs(server_id,id) ON DELETE CASCADE
);
CREATE INDEX catalog_job_events_cursor_idx ON panelio_media.catalog_job_events(server_id,job_id,id DESC);
