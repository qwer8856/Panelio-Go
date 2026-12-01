CREATE TABLE panelio_media.runtime_integrations (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    provider text NOT NULL CHECK (provider IN ('google_drive','qbittorrent')),
    enabled boolean NOT NULL,
    encrypted_config bytea,
    updated_by bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (server_id, provider),
    FOREIGN KEY (server_id, updated_by) REFERENCES panelio_media.users (server_id, id),
    CHECK ((enabled AND encrypted_config IS NOT NULL) OR (NOT enabled AND encrypted_config IS NULL))
);

CREATE TABLE panelio_media.integration_revisions (
    server_id bigint PRIMARY KEY REFERENCES panelio_media.servers,
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0)
);
INSERT INTO panelio_media.integration_revisions(server_id) SELECT id FROM panelio_media.servers;

ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked',
    'storage_job_created','storage_job_controlled','telegram_webhook_registered','integration_configured'));
