ALTER TABLE panelio_media.source_entries ADD COLUMN source_path text NOT NULL DEFAULT '';
UPDATE panelio_media.source_entries e SET source_path=CASE WHEN i.storage_kind='google_drive' THEN i.remote_path
    WHEN s.root_path='.' THEN i.relative_path
    WHEN left(i.relative_path,length(s.root_path)+1)=s.root_path||'/' THEN substring(i.relative_path from length(s.root_path)+2)
    ELSE i.relative_path END
FROM panelio_media.items i,panelio_media.sources s
WHERE i.server_id=e.server_id AND i.id=e.item_id AND s.server_id=e.server_id AND s.id=e.source_id;
ALTER TABLE panelio_media.source_entries ADD COLUMN directory_path text GENERATED ALWAYS AS
 (CASE WHEN strpos(reverse(source_path),'/')=0 THEN '' ELSE left(source_path,length(source_path)-strpos(reverse(source_path),'/')) END) STORED;
CREATE INDEX source_entries_path_idx ON panelio_media.source_entries(server_id,source_id,directory_path);
ALTER TABLE panelio_media.strm_files ADD COLUMN directory_path text NOT NULL DEFAULT '';
ALTER TABLE panelio_media.strm_files ADD COLUMN source_id bigint;
ALTER TABLE panelio_media.strm_files ADD CONSTRAINT strm_files_source_fk FOREIGN KEY(server_id,source_id) REFERENCES panelio_media.sources(server_id,id);
CREATE INDEX strm_files_directory_idx ON panelio_media.strm_files(server_id,export_id,directory_path,item_id);
CREATE TABLE panelio_media.scrape_slots (
    server_id bigint NOT NULL REFERENCES panelio_media.servers,
    slot integer NOT NULL CHECK(slot BETWEEN 1 AND 20),
    owner_token text NOT NULL,
    lease_until timestamptz NOT NULL,
    PRIMARY KEY(server_id,slot)
);
