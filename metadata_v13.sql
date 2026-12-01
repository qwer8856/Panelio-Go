ALTER TABLE panelio_media.runtime_integrations DROP CONSTRAINT runtime_integrations_provider_check;
ALTER TABLE panelio_media.runtime_integrations ADD CONSTRAINT runtime_integrations_provider_check CHECK(provider IN ('google_drive','qbittorrent','telegram','tmdb','tvdb','douban'));
ALTER TABLE panelio_media.module_settings DROP CONSTRAINT module_settings_module_check;
ALTER TABLE panelio_media.module_settings ADD CONSTRAINT module_settings_module_check CHECK(module IN ('system','access','nodes','scraping'));
DO $$ DECLARE fk record; BEGIN
 FOR fk IN SELECT conname FROM pg_constraint WHERE conrelid='panelio_media.item_metadata'::regclass AND confrelid='panelio_media.metadata_cache'::regclass LOOP
 EXECUTE format('ALTER TABLE panelio_media.item_metadata DROP CONSTRAINT %I',fk.conname);
 END LOOP;
END $$;
ALTER TABLE panelio_media.metadata_cache ADD COLUMN provider text NOT NULL DEFAULT 'tmdb' CHECK(provider IN ('tmdb','tvdb','douban','nfo'));
ALTER TABLE panelio_media.item_metadata ADD COLUMN provider text NOT NULL DEFAULT 'tmdb' CHECK(provider IN ('tmdb','tvdb','douban','nfo'));
ALTER TABLE panelio_media.metadata_cache DROP CONSTRAINT metadata_cache_pkey;
ALTER TABLE panelio_media.metadata_cache ADD PRIMARY KEY(server_id,provider,media_type,tmdb_id,language);
ALTER TABLE panelio_media.item_metadata ADD FOREIGN KEY(server_id,provider,media_type,tmdb_id,language) REFERENCES panelio_media.metadata_cache(server_id,provider,media_type,tmdb_id,language);
