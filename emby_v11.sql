ALTER TABLE panelio_media.items ADD COLUMN storage_kind text NOT NULL DEFAULT 'local' CHECK(storage_kind IN ('local','google_drive'));
ALTER TABLE panelio_media.items ADD COLUMN remote_file_id text;
ALTER TABLE panelio_media.items ADD COLUMN remote_md5 text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.items ADD COLUMN remote_path text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.items ADD COLUMN duration_ms bigint CHECK(duration_ms>=0);
ALTER TABLE panelio_media.items ADD COLUMN media_streams jsonb NOT NULL DEFAULT '[]';
ALTER TABLE panelio_media.items ADD COLUMN probed_at timestamptz;
CREATE UNIQUE INDEX media_drive_identity_idx ON panelio_media.items(server_id,remote_file_id) WHERE storage_kind='google_drive';
ALTER TABLE panelio_media.progress ADD COLUMN play_count integer NOT NULL DEFAULT 0;
ALTER TABLE panelio_media.progress ADD COLUMN last_played_at timestamptz;
ALTER TABLE panelio_media.progress ADD COLUMN is_favorite boolean NOT NULL DEFAULT false;
ALTER TABLE panelio_media.users ADD COLUMN allow_download boolean NOT NULL DEFAULT false;

CREATE TABLE panelio_media.emby_connections (
 token_hash bytea PRIMARY KEY REFERENCES panelio_media.sessions(token_hash) ON DELETE CASCADE,
 server_id bigint NOT NULL,
 user_id bigint NOT NULL,
 connection_id text NOT NULL,
 client text NOT NULL,
 version text NOT NULL,
 device text NOT NULL,
 device_id text NOT NULL,
 last_seen_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 capabilities jsonb NOT NULL DEFAULT '{}',
 UNIQUE(server_id,connection_id),
 FOREIGN KEY(server_id,user_id) REFERENCES panelio_media.users(server_id,id)
);
CREATE INDEX media_emby_connections_idx ON panelio_media.emby_connections(server_id,user_id,last_seen_at DESC);
CREATE TABLE panelio_media.playback_sessions (
 id text PRIMARY KEY,
 server_id bigint NOT NULL,
 user_id bigint NOT NULL,
 item_id bigint NOT NULL,
 auth_hash bytea NOT NULL,
 device_id text NOT NULL,
 client text NOT NULL,
 device text NOT NULL,
 line_key text NOT NULL,
 state text NOT NULL DEFAULT 'prepared' CHECK(state IN ('prepared','playing','paused','stopped','timed_out')),
 position_ms bigint NOT NULL DEFAULT 0 CHECK(position_ms>=0),
 completed boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 started_at timestamptz,
 last_seen_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 stopped_at timestamptz,
 FOREIGN KEY(server_id,user_id) REFERENCES panelio_media.users(server_id,id),
 FOREIGN KEY(server_id,item_id) REFERENCES panelio_media.items(server_id,id)
);
CREATE INDEX media_playback_active_idx ON panelio_media.playback_sessions(server_id,user_id,last_seen_at DESC) WHERE state IN ('playing','paused');
CREATE INDEX media_playback_history_idx ON panelio_media.playback_sessions(server_id,user_id,started_at DESC);
CREATE TABLE panelio_media.emby_preferences (
 server_id bigint NOT NULL,
 user_id bigint NOT NULL,
 preference_id text NOT NULL,
 data jsonb NOT NULL,
 PRIMARY KEY(server_id,user_id,preference_id),
 FOREIGN KEY(server_id,user_id) REFERENCES panelio_media.users(server_id,id) ON DELETE CASCADE
);
