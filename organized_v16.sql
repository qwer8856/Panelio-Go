ALTER TABLE panelio_media.storage_jobs DROP CONSTRAINT storage_jobs_kind_check;
ALTER TABLE panelio_media.storage_jobs ADD CONSTRAINT storage_jobs_kind_check
    CHECK(kind IN ('drive_download','qb_upload','organized_upload'));
ALTER TABLE panelio_media.storage_jobs ADD COLUMN target_relative_path text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.module_settings DROP CONSTRAINT module_settings_module_check;
ALTER TABLE panelio_media.module_settings ADD CONSTRAINT module_settings_module_check
    CHECK(module IN ('system','access','nodes','scraping','upload'));
CREATE TABLE panelio_media.organized_candidates (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    source_path text NOT NULL,
    size_bytes bigint NOT NULL,
    modified_ns bigint NOT NULL,
    stable_since timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(server_id,source_path)
);
