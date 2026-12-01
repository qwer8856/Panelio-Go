ALTER TABLE panelio_media.strm_exports ADD CONSTRAINT strm_exports_server_id_id_key UNIQUE(server_id,id);
ALTER TABLE panelio_media.catalog_jobs ADD CONSTRAINT catalog_jobs_server_id_id_key UNIQUE(server_id,id);
ALTER TABLE panelio_media.strm_exports ADD COLUMN job_id bigint;
ALTER TABLE panelio_media.strm_exports ADD CONSTRAINT strm_exports_job_fk
    FOREIGN KEY(server_id,job_id) REFERENCES panelio_media.catalog_jobs(server_id,id);
ALTER TABLE panelio_media.strm_exports ADD COLUMN generated_count integer NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX strm_exports_job_idx ON panelio_media.strm_exports(server_id,job_id) WHERE job_id IS NOT NULL;
CREATE TABLE panelio_media.strm_files (
    server_id bigint NOT NULL,
    export_id bigint NOT NULL,
    item_id bigint NOT NULL,
    filename text NOT NULL,
    encrypted_content bytea NOT NULL,
    nfo text,
    PRIMARY KEY(server_id,export_id,item_id),
    FOREIGN KEY(server_id,export_id) REFERENCES panelio_media.strm_exports(server_id,id),
    FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id)
);
