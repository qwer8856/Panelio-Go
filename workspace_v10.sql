ALTER TABLE panelio_media.users ADD COLUMN created_at timestamptz;
ALTER TABLE panelio_media.users ALTER COLUMN created_at SET DEFAULT clock_timestamp();
ALTER TABLE panelio_media.users ADD COLUMN updated_at timestamptz;
ALTER TABLE panelio_media.users ADD COLUMN revision bigint NOT NULL DEFAULT 1;
ALTER TABLE panelio_media.users ADD COLUMN note text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.users ADD COLUMN tags text[] NOT NULL DEFAULT '{}';
ALTER TABLE panelio_media.users ADD COLUMN max_concurrent integer CHECK(max_concurrent BETWEEN 0 AND 100);
ALTER TABLE panelio_media.users ADD COLUMN line_policy text NOT NULL DEFAULT 'all' CHECK(line_policy IN ('all','selected','none'));
ALTER TABLE panelio_media.users ADD COLUMN allowed_lines text[] NOT NULL DEFAULT '{}';
ALTER TABLE panelio_media.module_settings DROP CONSTRAINT module_settings_module_check;
ALTER TABLE panelio_media.module_settings ADD CONSTRAINT module_settings_module_check CHECK(module IN ('system','access','nodes'));

CREATE TABLE panelio_media.playback_entries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    line_key text NOT NULL,
    name text NOT NULL,
    base_url text NOT NULL,
    purpose text NOT NULL CHECK(purpose IN ('entry','play_egress')),
    enabled boolean NOT NULL DEFAULT true,
    note text NOT NULL DEFAULT '',
    token_hash bytea NOT NULL,
    encrypted_token bytea NOT NULL,
    revision bigint NOT NULL DEFAULT 1,
    last_checked_at timestamptz,
    last_success_at timestamptz,
    health text NOT NULL DEFAULT 'unknown' CHECK(health IN ('unknown','healthy','unreachable')),
    deleted_at timestamptz,
    created_by bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(server_id,line_key),
    UNIQUE(server_id,id),
    FOREIGN KEY(server_id,created_by) REFERENCES panelio_media.users(server_id,id)
);
ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked',
    'storage_job_created','storage_job_controlled','telegram_webhook_registered','integration_configured',
    'module_configured','subtitle_created','subtitle_deleted','account_created','account_configured',
    'entry_created','entry_configured','entry_deleted','entry_config_viewed'));
