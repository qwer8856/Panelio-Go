CREATE TABLE panelio_media.libraries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    library_key text NOT NULL,
    name text NOT NULL,
    media_type text NOT NULL CHECK (media_type IN ('mixed','movie','tv')),
    enabled boolean NOT NULL DEFAULT true,
    revision bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(server_id,id), UNIQUE(server_id,library_key)
);
CREATE TABLE panelio_media.sources (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL,
    library_id bigint NOT NULL,
    source_key text NOT NULL,
    name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('local','google_drive')),
    root_path text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    revision bigint NOT NULL DEFAULT 1,
    last_scan_at timestamptz,
    last_full_scan_at timestamptz,
    UNIQUE(server_id,id), UNIQUE(server_id,source_key),
    FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id)
);
CREATE TABLE panelio_media.source_entries (
    server_id bigint NOT NULL,
    source_id bigint NOT NULL,
    item_id bigint NOT NULL,
    PRIMARY KEY(server_id,source_id,item_id),
    FOREIGN KEY(server_id,source_id) REFERENCES panelio_media.sources(server_id,id),
    FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id)
);
CREATE INDEX source_entries_item_idx ON panelio_media.source_entries(server_id,item_id);
INSERT INTO panelio_media.libraries(server_id,library_key,name,media_type)
    SELECT id,'builtin','本地媒体库','mixed' FROM panelio_media.servers;
INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path)
    SELECT server_id,id,'builtin','默认本地目录','local','.' FROM panelio_media.libraries WHERE library_key='builtin';
INSERT INTO panelio_media.source_entries(server_id,source_id,item_id)
    SELECT i.server_id,s.id,i.id FROM panelio_media.items i JOIN panelio_media.sources s
    ON s.server_id=i.server_id AND s.source_key='builtin' WHERE i.available;

ALTER TABLE panelio_media.items ADD COLUMN metadata_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE panelio_media.items ADD COLUMN metadata_locked boolean NOT NULL DEFAULT false;
ALTER TABLE panelio_media.items ADD COLUMN metadata_state text NOT NULL DEFAULT 'unmatched'
    CHECK(metadata_state IN ('unmatched','pending','matched','review','failed'));
CREATE TABLE panelio_media.metadata_cache (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    media_type text NOT NULL CHECK(media_type IN ('movie','tv')),
    tmdb_id bigint NOT NULL CHECK(tmdb_id>0),
    language text NOT NULL,
    title text NOT NULL,
    data jsonb NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,media_type,tmdb_id,language)
);
CREATE TABLE panelio_media.item_metadata (
    server_id bigint NOT NULL,
    item_id bigint NOT NULL,
    media_type text NOT NULL,
    tmdb_id bigint NOT NULL,
    language text NOT NULL,
    season integer,
    episode integer,
    episode_data jsonb,
    matched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,item_id),
    FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id),
    FOREIGN KEY(server_id,media_type,tmdb_id,language) REFERENCES panelio_media.metadata_cache(server_id,media_type,tmdb_id,language)
);
CREATE TABLE panelio_media.metadata_search_cache (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    cache_key text NOT NULL,
    data jsonb NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,cache_key)
);
CREATE TABLE panelio_media.metadata_episode_cache (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    tmdb_id bigint NOT NULL,
    season integer NOT NULL,
    episode integer NOT NULL,
    language text NOT NULL,
    data jsonb NOT NULL,
    fetched_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,tmdb_id,season,episode,language)
);
CREATE TABLE panelio_media.catalog_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    kind text NOT NULL CHECK(kind IN ('scan_full','scan_incremental','scrape')),
    scope_key text NOT NULL,
    payload jsonb NOT NULL,
    requested_by bigint NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','paused','completed','failed','cancelled')),
    attempts integer NOT NULL DEFAULT 0,
    owner_token text,
    lease_until timestamptz,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    cursor_item_id bigint NOT NULL DEFAULT 0,
    result jsonb NOT NULL DEFAULT '{}',
    result_code text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_at timestamptz,
    finished_at timestamptz,
    FOREIGN KEY(server_id,requested_by) REFERENCES panelio_media.users(server_id,id)
);
CREATE UNIQUE INDEX catalog_jobs_active_idx ON panelio_media.catalog_jobs(server_id,kind,scope_key)
    WHERE status IN ('queued','running','paused');
CREATE INDEX catalog_jobs_dispatch_idx ON panelio_media.catalog_jobs(server_id,status,available_at,id);
CREATE TABLE panelio_media.provider_cooldowns (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    provider text NOT NULL,
    retry_at timestamptz NOT NULL,
    PRIMARY KEY(server_id,provider)
);
CREATE TABLE panelio_media.strm_exports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL,
    library_id bigint NOT NULL,
    user_id bigint NOT NULL,
    token_hash bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id),
    FOREIGN KEY(server_id,user_id) REFERENCES panelio_media.users(server_id,id)
);
ALTER TABLE panelio_media.task_definitions DROP CONSTRAINT task_definitions_task_key_check;
ALTER TABLE panelio_media.task_definitions ADD CONSTRAINT task_definitions_task_key_check
    CHECK(task_key IN ('infrastructure.health','library.scan','library.incremental','sessions.cleanup'));
ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked'));
