CREATE TABLE panelio_media.audit_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    actor_id bigint NOT NULL,
    action text NOT NULL CHECK (action IN ('account_enabled', 'account_disabled', 'scan_requested')),
    target_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (server_id, actor_id) REFERENCES panelio_media.users (server_id, id)
);
CREATE INDEX media_audit_server_idx ON panelio_media.audit_events (server_id, id DESC);
