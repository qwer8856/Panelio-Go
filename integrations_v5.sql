CREATE TABLE panelio_media.storage_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    kind text NOT NULL CHECK(kind IN ('drive_download','qb_upload')),
    source_key text NOT NULL,
    google_file_id text NOT NULL DEFAULT '',
    source_relative_path text NOT NULL DEFAULT '',
    destination_relative_path text NOT NULL DEFAULT '',
    file_name text NOT NULL,
    google_parent_id text NOT NULL DEFAULT '',
    size_bytes bigint NOT NULL DEFAULT 0 CHECK(size_bytes>=0),
    md5_checksum text NOT NULL DEFAULT '',
    source_modified_ns bigint NOT NULL DEFAULT 0,
    offset_bytes bigint NOT NULL DEFAULT 0 CHECK(offset_bytes>=0),
    upload_session bytea,
    result_file_id text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','paused','completed','failed','cancelled')),
    attempts integer NOT NULL DEFAULT 0,
    owner_token text,
    lease_until timestamptz,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    result_code text NOT NULL DEFAULT '',
    requested_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_at timestamptz,
    finished_at timestamptz,
    FOREIGN KEY(server_id,requested_by) REFERENCES panelio_media.users(server_id,id),
    UNIQUE(server_id,kind,source_key),
    UNIQUE(server_id,id)
);
CREATE INDEX storage_jobs_dispatch_idx ON panelio_media.storage_jobs(server_id,status,available_at,id);
CREATE INDEX storage_jobs_history_idx ON panelio_media.storage_jobs(server_id,id DESC);

CREATE TABLE panelio_media.telegram_updates (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    update_id bigint NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,update_id)
);
CREATE TABLE panelio_media.telegram_outbox (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    chat_id text NOT NULL,
    message_text text NOT NULL CHECK(octet_length(message_text)<=4096),
    dedupe_key text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','sending','sent','failed')),
    attempts integer NOT NULL DEFAULT 0,
    owner_token text,
    lease_until timestamptz,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    sent_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(server_id,dedupe_key)
);
CREATE INDEX telegram_outbox_dispatch_idx ON panelio_media.telegram_outbox(server_id,status,available_at,id);

ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked',
    'storage_job_created','storage_job_controlled'));
