CREATE TABLE panelio_media.http_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    user_id bigint,
    username text NOT NULL DEFAULT '',
    line_key text NOT NULL,
    node_key text NOT NULL,
    event_type text NOT NULL CHECK (event_type IN ('login', 'stream')),
    status_code integer NOT NULL CHECK (status_code BETWEEN 100 AND 599),
    sent_bytes bigint NOT NULL DEFAULT 0 CHECK (sent_bytes >= 0),
    duration_ms bigint NOT NULL CHECK (duration_ms >= 0),
    remote_ip inet,
    received_host text NOT NULL,
    client text NOT NULL,
    item_id bigint,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    FOREIGN KEY (server_id, user_id) REFERENCES panelio_media.users (server_id, id),
    FOREIGN KEY (server_id, item_id) REFERENCES panelio_media.items (server_id, id)
);
CREATE INDEX media_http_events_time_idx ON panelio_media.http_events (server_id, created_at DESC);
CREATE INDEX media_http_events_user_idx ON panelio_media.http_events (server_id, user_id, created_at DESC);
CREATE INDEX media_http_events_node_idx ON panelio_media.http_events (server_id, node_key, created_at DESC);

CREATE TABLE panelio_media.live_streams (
    id text PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    user_id bigint NOT NULL,
    item_id bigint NOT NULL,
    line_key text NOT NULL,
    node_key text NOT NULL,
    client text NOT NULL,
    sent_bytes bigint NOT NULL DEFAULT 0 CHECK (sent_bytes >= 0),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    last_seen_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    FOREIGN KEY (server_id, user_id) REFERENCES panelio_media.users (server_id, id),
    FOREIGN KEY (server_id, item_id) REFERENCES panelio_media.items (server_id, id)
);
CREATE INDEX media_live_streams_active_idx ON panelio_media.live_streams (server_id, last_seen_at) WHERE finished_at IS NULL;

CREATE TABLE panelio_media.nodes (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    node_key text NOT NULL,
    name text NOT NULL,
    line_key text NOT NULL,
    started_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL,
    PRIMARY KEY (server_id, node_key)
);

CREATE TABLE panelio_media.task_definitions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    task_key text NOT NULL CHECK (task_key IN ('infrastructure.health', 'library.scan', 'sessions.cleanup')),
    name text NOT NULL,
    category text NOT NULL,
    description text NOT NULL,
    enabled boolean NOT NULL DEFAULT false,
    mode text NOT NULL DEFAULT 'interval' CHECK (mode IN ('interval', 'cron')),
    interval_seconds integer NOT NULL CHECK (interval_seconds BETWEEN 5 AND 2678400),
    cron_expression text NOT NULL DEFAULT '',
    timezone text NOT NULL DEFAULT 'Asia/Shanghai',
    timeout_seconds integer NOT NULL DEFAULT 60 CHECK (timeout_seconds BETWEEN 5 AND 3600),
    max_attempts integer NOT NULL DEFAULT 1 CHECK (max_attempts BETWEEN 1 AND 4),
    next_run_at timestamptz,
    updated_by bigint,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    revision bigint NOT NULL DEFAULT 1,
    UNIQUE (server_id, task_key),
    UNIQUE (server_id, id),
    FOREIGN KEY (server_id, updated_by) REFERENCES panelio_media.users (server_id, id)
);

CREATE TABLE panelio_media.task_runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL,
    task_id bigint NOT NULL,
    trigger_type text NOT NULL CHECK (trigger_type IN ('scheduled', 'manual')),
    requested_by bigint,
    status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    attempts integer NOT NULL DEFAULT 0,
    owner_token text,
    node_key text NOT NULL DEFAULT '',
    lease_until timestamptz,
    available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_at timestamptz,
    finished_at timestamptz,
    result_code text NOT NULL DEFAULT '',
    result_count bigint,
    FOREIGN KEY (server_id, task_id) REFERENCES panelio_media.task_definitions (server_id, id),
    FOREIGN KEY (server_id, requested_by) REFERENCES panelio_media.users (server_id, id)
);
CREATE UNIQUE INDEX media_task_one_active_idx ON panelio_media.task_runs (server_id, task_id)
    WHERE status IN ('queued', 'running');
CREATE INDEX media_task_runs_time_idx ON panelio_media.task_runs (server_id, created_at DESC);

ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK (action IN ('account_enabled', 'account_disabled', 'scan_requested', 'task_configured', 'task_triggered'));
