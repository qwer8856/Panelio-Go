ALTER TABLE panelio_media.libraries
 ADD COLUMN kind text NOT NULL DEFAULT 'physical' CHECK(kind IN ('physical','virtual')),
 ADD COLUMN description text NOT NULL DEFAULT '',
 ADD COLUMN virtual_config jsonb NOT NULL DEFAULT '{}',
 ADD COLUMN virtual_status text NOT NULL DEFAULT '',
 ADD COLUMN virtual_updated_at timestamptz,
 ADD COLUMN virtual_next_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 ADD COLUMN virtual_owner text,
 ADD COLUMN virtual_lease_until timestamptz;
ALTER TABLE panelio_media.sources DROP CONSTRAINT sources_kind_check;
ALTER TABLE panelio_media.sources ADD CONSTRAINT sources_kind_check CHECK(kind IN ('local','google_drive','virtual'));
ALTER TABLE panelio_media.sources ADD COLUMN display_path text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.libraries DROP CONSTRAINT library_cover_size;
ALTER TABLE panelio_media.libraries ADD CONSTRAINT library_cover_size CHECK(octet_length(cover_content)<=16777216 AND length(cover_url)<=2048);
CREATE TABLE panelio_media.library_tombstones(server_id bigint NOT NULL REFERENCES panelio_media.servers,library_key text NOT NULL,PRIMARY KEY(server_id,library_key));
DO $$ DECLARE old_check text; BEGIN
 SELECT substring(pg_get_constraintdef(oid) from 7) INTO old_check FROM pg_constraint
 WHERE conrelid='panelio_media.audit_events'::regclass AND conname='audit_events_action_check';
 ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
 EXECUTE 'ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check CHECK ('||old_check||' OR action IN (''library_deleted'',''library_cover_configured'',''virtual_library_refreshed''))';
END $$;

CREATE TABLE panelio_media.library_runs (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 server_id bigint NOT NULL,
 library_id bigint NOT NULL,
 requested_by bigint NOT NULL,
 request_key text NOT NULL,
 request_hash text NOT NULL,
 mode text NOT NULL CHECK(mode IN ('incremental','overwrite','full')),
 concurrency integer NOT NULL CHECK(concurrency BETWEEN 1 AND 20),
 providers jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(server_id,id), UNIQUE(server_id,requested_by,request_key),
 FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.library_run_sources (
 server_id bigint NOT NULL, run_id bigint NOT NULL, source_id bigint NOT NULL,
 source_revision bigint NOT NULL, root_path text NOT NULL, display_path text NOT NULL,
 scan_job_id bigint, scrape_job_id bigint,
 PRIMARY KEY(server_id,run_id,source_id),
 FOREIGN KEY(server_id,run_id) REFERENCES panelio_media.library_runs(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.library_cover_designs (
 server_id bigint NOT NULL, library_id bigint NOT NULL,
 revision bigint NOT NULL DEFAULT 1, config jsonb NOT NULL DEFAULT '{}',
 rotate_enabled boolean NOT NULL DEFAULT false,
 next_rotation_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 rotation_cursor integer NOT NULL DEFAULT 0,
 owner_token text, lease_until timestamptz,
 status text NOT NULL DEFAULT '', updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(server_id,library_id),
 FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.library_cover_assets (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 server_id bigint NOT NULL, library_id bigint NOT NULL,
 kind text NOT NULL CHECK(kind IN ('poster','scene','logo')),
 content bytea NOT NULL CHECK(octet_length(content)<=8388608),
 mime text NOT NULL, created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(server_id,id),
 FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.virtual_rank_entries (
 server_id bigint NOT NULL, library_id bigint NOT NULL, position integer NOT NULL,
 provider text NOT NULL DEFAULT 'tmdb', media_type text NOT NULL,
 provider_id bigint NOT NULL, title text NOT NULL DEFAULT '',
 PRIMARY KEY(server_id,library_id,position),
 FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.library_virtual_secrets (
 server_id bigint NOT NULL, library_id bigint NOT NULL, encrypted_headers bytea NOT NULL,
 PRIMARY KEY(server_id,library_id),
 FOREIGN KEY(server_id,library_id) REFERENCES panelio_media.libraries(server_id,id) ON DELETE CASCADE
);
CREATE TABLE panelio_media.cached_media_items (
 server_id bigint NOT NULL,item_id bigint NOT NULL,cache_key text NOT NULL,
 expires_at timestamptz NOT NULL,
 PRIMARY KEY(server_id,item_id),
 FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id) ON DELETE CASCADE
);

CREATE OR REPLACE FUNCTION panelio_media.work_directory(value text) RETURNS text
 LANGUAGE SQL IMMUTABLE PARALLEL SAFE AS $$
 SELECT regexp_replace(value,'(^|/)(season[ ._-]*[0-9]+|s[0-9]+|第[^/]{1,6}季|specials)(/.*)?$','','i')
$$;
CREATE VIEW panelio_media.library_work_items AS
 SELECT e.server_id,s.library_id,s.id AS source_id,s.kind AS source_kind,s.name AS source_name,
 s.root_path,s.display_path,e.source_path,e.directory_path,
 panelio_media.work_directory(e.directory_path) AS work_directory,
 md5(CASE WHEN s.kind='virtual' AND m.tmdb_id IS NOT NULL THEN 'virtual:'||s.id||':'||m.provider||':'||m.media_type||':'||m.tmdb_id
 ELSE s.id||':'||CASE WHEN panelio_media.work_directory(e.directory_path)='' AND e.directory_path='' THEN '@file:'||i.id ELSE panelio_media.work_directory(e.directory_path) END END) AS work_key,
 i.id AS item_id,i.title AS filename,i.storage_kind,i.size_bytes,i.modified_at,i.metadata_state,i.metadata_locked,i.metadata_revision,
 coalesce(i.duration_ms,0) AS duration_ms,
 m.provider,coalesce(m.media_type,nullif(l.media_type,'mixed'),'') AS media_type,m.tmdb_id,coalesce(m.season,substring(i.title from '(?i)s([0-9]{1,3})e')::integer) AS season,coalesce(m.episode,substring(i.title from '(?i)s[0-9]{1,3}e([0-9]{1,4})')::integer) AS episode,m.episode_data,m.matched_at,
 c.title AS matched_title,c.data AS metadata,c.data->>'poster_path' AS poster_path
 FROM panelio_media.source_entries e
 JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
 JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
 JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id
 LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id
 LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
 WHERE s.enabled AND l.enabled AND i.available;
