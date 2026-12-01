CREATE TABLE panelio_media.admin_notifications (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 server_id bigint NOT NULL REFERENCES panelio_media.servers,
 fingerprint text NOT NULL,
 window_started_at timestamptz NOT NULL,
 severity text NOT NULL CHECK(severity IN ('info','warning','error')),
 component text NOT NULL,
 code text NOT NULL,
 title text NOT NULL,
 body text NOT NULL,
 occurrences integer NOT NULL DEFAULT 1 CHECK(occurrences BETWEEN 1 AND 10000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(server_id,fingerprint,window_started_at),
 UNIQUE(server_id,id)
);
CREATE INDEX media_admin_notifications_recent_idx ON panelio_media.admin_notifications(server_id,id DESC);
CREATE TABLE panelio_media.admin_notification_reads (
 server_id bigint NOT NULL,
 notification_id bigint NOT NULL,
 user_id bigint NOT NULL,
 read_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(server_id,notification_id,user_id),
 FOREIGN KEY(server_id,notification_id) REFERENCES panelio_media.admin_notifications(server_id,id) ON DELETE CASCADE,
 FOREIGN KEY(server_id,user_id) REFERENCES panelio_media.users(server_id,id) ON DELETE CASCADE
);
CREATE INDEX media_admin_notification_unread_idx ON panelio_media.admin_notification_reads(server_id,user_id,notification_id);
