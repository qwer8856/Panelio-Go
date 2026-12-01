ALTER TABLE panelio_media.runtime_integrations DROP CONSTRAINT runtime_integrations_provider_check;
ALTER TABLE panelio_media.runtime_integrations ADD CONSTRAINT runtime_integrations_provider_check
    CHECK(provider IN ('google_drive','qbittorrent','telegram','tmdb'));

CREATE TABLE panelio_media.module_settings (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    module text NOT NULL CHECK(module IN ('system','access')),
    data jsonb NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK(revision>0),
    updated_by bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,module),
    FOREIGN KEY(server_id,updated_by) REFERENCES panelio_media.users(server_id,id)
);
CREATE TABLE panelio_media.system_logs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    level text NOT NULL CHECK(level IN ('info','warning','error')),
    component text NOT NULL,
    code text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX system_logs_time_idx ON panelio_media.system_logs(server_id,created_at DESC);
CREATE TABLE panelio_media.subtitles (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL,
    item_id bigint NOT NULL,
    language text NOT NULL,
    format text NOT NULL CHECK(format IN ('srt','vtt','ass')),
    name text NOT NULL,
    content bytea NOT NULL CHECK(octet_length(content) BETWEEN 1 AND 1048576),
    checksum text NOT NULL,
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(server_id,item_id,checksum),
    FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id),
    FOREIGN KEY(server_id,created_by) REFERENCES panelio_media.users(server_id,id)
);
ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked',
    'storage_job_created','storage_job_controlled','telegram_webhook_registered','integration_configured',
    'module_configured','subtitle_created','subtitle_deleted'));
