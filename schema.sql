CREATE SCHEMA IF NOT EXISTS panelio_media;

CREATE TABLE panelio_media.servers (
    id bigint PRIMARY KEY CHECK (id > 0)
);

CREATE TABLE panelio_media.users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    username text NOT NULL,
    password_hash bytea NOT NULL,
    is_admin boolean NOT NULL DEFAULT false,
    disabled boolean NOT NULL DEFAULT false,
    valid_until timestamptz,
    UNIQUE (server_id, username),
    UNIQUE (server_id, id)
);

CREATE TABLE panelio_media.sessions (
    token_hash bytea PRIMARY KEY,
    server_id bigint NOT NULL,
    user_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (server_id, user_id) REFERENCES panelio_media.users (server_id, id) ON DELETE CASCADE
);

CREATE INDEX media_sessions_expiration_idx
    ON panelio_media.sessions (expires_at);
CREATE INDEX media_sessions_user_idx
    ON panelio_media.sessions (server_id, user_id, created_at);

CREATE TABLE panelio_media.items (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    relative_path text NOT NULL,
    title text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    modified_at timestamptz NOT NULL,
    available boolean NOT NULL DEFAULT true,
    UNIQUE (server_id, relative_path),
    UNIQUE (server_id, id)
);
CREATE INDEX media_items_catalog_idx ON panelio_media.items (server_id, id) WHERE available;

CREATE TABLE panelio_media.progress (
    server_id bigint NOT NULL,
    user_id bigint NOT NULL,
    item_id bigint NOT NULL,
    position_ms bigint NOT NULL CHECK (position_ms >= 0),
    finished boolean NOT NULL,
    revision bigint NOT NULL CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (server_id, user_id, item_id),
    FOREIGN KEY (server_id, user_id) REFERENCES panelio_media.users (server_id, id) ON DELETE CASCADE,
    FOREIGN KEY (server_id, item_id) REFERENCES panelio_media.items (server_id, id) ON DELETE CASCADE
);

CREATE TABLE panelio_media.scan_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    requested_by bigint NOT NULL,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed', 'failed')),
    item_count integer,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    FOREIGN KEY (server_id, requested_by) REFERENCES panelio_media.users (server_id, id)
);
CREATE UNIQUE INDEX media_scan_pending_idx
    ON panelio_media.scan_jobs (server_id) WHERE status = 'pending';
