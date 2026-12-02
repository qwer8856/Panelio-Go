ALTER TABLE panelio_media.module_settings DROP CONSTRAINT module_settings_module_check;
ALTER TABLE panelio_media.module_settings ADD CONSTRAINT module_settings_module_check CHECK(module IN ('system','access','nodes','scraping','upload','playback'));
CREATE TABLE panelio_media.media_probe_jobs (
 server_id bigint NOT NULL,
 item_id bigint NOT NULL,
 snapshot text NOT NULL,
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','completed','failed','stale')),
 owner_token text,
 lease_until timestamptz,
 attempts integer NOT NULL DEFAULT 0,
 result_code text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(server_id,item_id),
 FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id) ON DELETE CASCADE
);
CREATE INDEX media_probe_jobs_dispatch_idx ON panelio_media.media_probe_jobs(server_id,status,updated_at);
