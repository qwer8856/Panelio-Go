package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func optionalPositiveID(text string) (int64, bool) {
	if text == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(text, 10, 64)
	return id, err == nil && id > 0
}
func validLabel(value string) bool {
	return strings.TrimSpace(value) == value && len(value) > 0 && len(value) <= 128 && !strings.ContainsFunc(value, unicode.IsControl)
}
func validMediaType(value string) bool { return value == "movie" || value == "tv" || value == "mixed" }
func validSourcePath(value string) bool {
	return value != "" && len(value) <= 2048 && path.Clean(value) == value && !strings.HasPrefix(value, "/") && value != ".." && !strings.HasPrefix(value, "../") && !strings.ContainsAny(value, "\\:\x00\r\n")
}

func (api *mediaAPI) registerCatalogRoutes(mux *http.ServeMux) {
	routes := []struct {
		pattern string
		handler func(http.ResponseWriter, *http.Request, mediaUser)
	}{
		{"GET /api/v1/admin/libraries", api.listLibraries}, {"POST /api/v1/admin/libraries", api.createLibrary},
		{"PATCH /api/v1/admin/libraries/{id}", api.configureLibrary},
		{"DELETE /api/v1/admin/libraries/{id}", api.deleteLibrary},
		{"POST /api/v1/admin/libraries/{id}/ingest", api.ingestLibrary},
		{"GET /api/v1/admin/library-runs/{id}", api.libraryRun},
		{"GET /api/v1/admin/libraries/{id}/works", api.libraryWorks},
		{"GET /api/v1/admin/libraries/{id}/works/{work}", api.libraryWorkDetail},
		{"POST /api/v1/admin/virtual-libraries", api.writeVirtualLibrary},
		{"PATCH /api/v1/admin/virtual-libraries/{id}", api.writeVirtualLibrary},
		{"POST /api/v1/admin/virtual-libraries/{id}/refresh", api.refreshVirtualLibrary},
		{"GET /api/v1/admin/libraries/{id}/cover-design", api.getCoverDesign},
		{"PUT /api/v1/admin/libraries/{id}/cover-design", api.putCoverDesign},
		{"POST /api/v1/admin/libraries/{id}/cover-render", api.renderCoverDesign},
		{"POST /api/v1/admin/libraries/{id}/cover-rotate", api.rotateCoverDesign},
		{"POST /api/v1/admin/libraries/{id}/cover-assets", api.uploadCoverAsset},
		{"GET /api/v1/admin/libraries/{id}/cover-assets/{asset}", api.getCoverAsset},
		{"GET /api/v1/admin/libraries/{id}/cover", api.libraryCover},
		{"POST /api/v1/admin/libraries/{id}/scan", api.scanLibraries}, {"POST /api/v1/admin/libraries/scan", api.scanLibraries},
		{"POST /api/v1/admin/sources", api.createSource}, {"PATCH /api/v1/admin/sources/{id}", api.configureSource},
		{"GET /api/v1/admin/catalog/items", api.catalogItems},
		{"GET /api/v1/admin/catalog/folders", api.catalogFolders},
		{"GET /api/v1/admin/catalog/browser", api.catalogBrowser},
		{"GET /api/v1/admin/catalog/summary", api.catalogSummary},
		{"GET /api/v1/admin/catalog/jobs", api.listCatalogJobs}, {"POST /api/v1/admin/catalog/jobs", api.createCatalogJob},
		{"GET /api/v1/admin/catalog/jobs/{id}", api.catalogJobDetail},
		{"GET /api/v1/admin/catalog/jobs/{id}/items", api.catalogJobItems},
		{"GET /api/v1/admin/catalog/jobs/{id}/events", api.catalogJobEvents},
		{"DELETE /api/v1/admin/catalog/jobs/{id}", api.deleteCatalogJob},
		{"POST /api/v1/admin/catalog/jobs/{id}/control", api.controlCatalogJob},
		{"POST /api/v1/admin/catalog/jobs/{id}/retry-items", api.retryScrapeFiles},
		{"GET /api/v1/items/{id}/metadata", api.getMetadata},
		{"POST /api/v1/admin/items/{id}/match", api.requestMetadataMatch},
		{"GET /api/v1/admin/strm/exports", api.listSTRMExports}, {"POST /api/v1/admin/strm/exports", api.exportSTRM},
		{"POST /api/v1/admin/strm/jobs/{id}/download", api.downloadPreparedSTRM},
		{"POST /api/v1/admin/strm/exports/{id}/download", api.downloadStoredSTRM},
		{"GET /api/v1/admin/strm/exports/{id}/files", api.listSTRMFiles},
		{"DELETE /api/v1/admin/strm/exports/{id}", api.revokeSTRM},
	}
	for _, route := range routes {
		mux.HandleFunc(route.pattern, api.protect(!strings.HasPrefix(route.pattern, "GET /api/v1/items/"), route.handler))
	}
	mux.HandleFunc("GET /api/v1/strm/{export}/{id}/stream", api.strmStream)
}

func catalogError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "catalog_state_conflict")
		return true
	}
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && (constraint.Code == "23505" || constraint.Code == "23503") {
		writeError(w, 409, "catalog_state_conflict")
		return true
	}
	writeError(w, 503, "database_unavailable")
	return true
}
func catalogAudit(ctx context.Context, tx pgx.Tx, serverID, actorID, targetID int64, action string) error {
	_, err := tx.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,$3,$4)`, serverID, actorID, action, targetID)
	return err
}
func (api *mediaAPI) listLibraries(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	libraries, err := api.db.Query(ctx, `SELECT l.id,l.name,l.media_type,l.enabled,l.revision,l.cover_url,(l.cover_content IS NOT NULL) AS has_cover,l.kind,l.description,l.virtual_config,l.virtual_status,l.virtual_updated_at,
		(SELECT count(DISTINCT w.work_key) FROM panelio_media.library_work_items w WHERE w.server_id=l.server_id AND w.library_id=l.id) AS work_count,
        (SELECT count(DISTINCT e.item_id) FROM panelio_media.sources s JOIN panelio_media.source_entries e
        ON e.server_id=s.server_id AND e.source_id=s.id JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id
        WHERE s.server_id=l.server_id AND s.library_id=l.id AND s.enabled AND i.available) AS item_count
        FROM panelio_media.libraries l WHERE l.server_id=$1 ORDER BY l.id`, api.serverID)
	if catalogError(w, err) {
		return
	}
	items, err := pgx.CollectRows(libraries, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	sources, err := api.db.Query(ctx, `SELECT id,library_id,name,kind,root_path,display_path,enabled,revision,last_scan_at,last_full_scan_at
        FROM panelio_media.sources WHERE server_id=$1 ORDER BY id`, api.serverID)
	if catalogError(w, err) {
		return
	}
	sourceItems, err := pgx.CollectRows(sources, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	config, _, err := api.scrapingConfig(ctx)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"libraries": items, "sources": sourceItems, "google_drive_configured": api.integrationSnapshot().drive.enabled(), "tmdb_configured": api.tmdbSnapshot() != nil && api.tmdbSnapshot().token != "", "metadata_providers": api.metadataProviderStatus(), "scrape_providers": config.Providers, "scrape_concurrency": config.Concurrency, "strm_configured": api.playbackPublicAddress(r.Context()) != "", "strm_database_ready": len(api.integrationSnapshot().transferKey) == 32})
}
func (api *mediaAPI) createLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.writeLibrary(w, r, user, false)
}
func (api *mediaAPI) configureLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.writeLibrary(w, r, user, true)
}
func (api *mediaAPI) configureSource(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.configureCatalogEntity(w, r, user, true)
}
func (api *mediaAPI) configureCatalogEntity(w http.ResponseWriter, r *http.Request, user mediaUser, source bool) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Name     string `json:"name"`
		Enabled  *bool  `json:"enabled"`
		Revision int64  `json:"revision"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !validLabel(input.Name) || input.Enabled == nil || input.Revision < 1 {
		writeError(w, 400, "invalid_library")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", -api.serverID)
	table, action := "libraries", "library_configured"
	if source {
		table, action = "sources", "source_configured"
	}
	if err == nil {
		err = tx.QueryRow(ctx, `UPDATE panelio_media.`+table+` SET name=$3,enabled=$4,revision=revision+1 WHERE server_id=$1 AND id=$2 AND revision=$5 RETURNING id`, api.serverID, id, input.Name, *input.Enabled, input.Revision).Scan(&id)
	}
	if err == nil {
		err = refreshAvailability(ctx, tx, api.serverID)
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, action)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}
func (api *mediaAPI) createSource(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		LibraryID int64  `json:"library_id"`
		Name      string `json:"name"`
		Root      string `json:"root_path"`
		Kind      string `json:"kind"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Kind == "" {
		input.Kind = "local"
	}
	if input.LibraryID <= 0 || !validLabel(input.Name) || len(input.Root) > 200 || !allowedFilter(input.Kind, "local", "google_drive") || (input.Kind == "local" && !validSourcePath(input.Root)) || (input.Kind == "google_drive" && input.Root != "" && !googleFileIDPattern.MatchString(input.Root)) {
		writeError(w, 400, "invalid_source")
		return
	}
	if input.Kind == "local" {
		check, err := api.root.OpenRoot(input.Root)
		if err != nil {
			writeError(w, 400, "source_directory_unavailable")
			return
		}
		check.Close()
	} else if runtime := api.integrationSnapshot(); runtime.drive == nil || !runtime.drive.enabled() {
		writeError(w, 409, "google_drive_not_configured")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path)
	 SELECT $1,id,$3,$4,$5,$6 FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled RETURNING id`, api.serverID, input.LibraryID, randomID(), input.Name, input.Kind, input.Root).Scan(&id)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "source_created")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 201, map[string]any{"id": id})
	}
}
func (api *mediaAPI) catalogItems(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	libraryID, ok := optionalPositiveID(r.URL.Query().Get("library_id"))
	if !ok {
		writeError(w, 400, "invalid_library")
		return
	}
	query, state := r.URL.Query().Get("q"), r.URL.Query().Get("state")
	mediaType, sortName := r.URL.Query().Get("media_type"), r.URL.Query().Get("sort")
	order := map[string]string{"": "i.id", "updated": "i.modified_at DESC,i.id DESC", "added": "i.id DESC", "title": "coalesce(c.title,i.title),i.id", "episode": "coalesce(m.season,substring(i.title from '(?i)s([0-9]{1,3})e')::integer,0),coalesce(m.episode,substring(i.title from '(?i)s[0-9]{1,3}e([0-9]{1,4})')::integer,0),i.title,i.id"}[sortName]
	if order == "" || !map[string]bool{"": true, "movie": true, "tv": true}[mediaType] {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	sourceID, valid := optionalPositiveID(r.URL.Query().Get("source_id"))
	directory := r.URL.Query().Get("directory")
	hasDirectory := r.URL.Query().Has("directory")
	if !valid || !validVirtualDirectory(directory) || (hasDirectory && sourceID <= 0) {
		writeError(w, 400, "invalid_catalog_folder")
		return
	}
	if len(query) > 200 || !map[string]bool{"": true, "unmatched": true, "pending": true, "matched": true, "review": true, "failed": true}[state] {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	season := -1
	if text := r.URL.Query().Get("season"); text != "" {
		var e error
		season, e = strconv.Atoi(text)
		if e != nil || season < 0 || season > 999 {
			writeError(w, 400, "invalid_catalog_filter")
			return
		}
	}
	rows, err := api.db.Query(ctx, `SELECT i.id,i.title,i.size_bytes,i.modified_at,i.storage_kind,i.remote_file_id,i.remote_path,i.duration_ms,i.metadata_state,i.metadata_revision,i.metadata_locked,
        m.media_type,CASE WHEN m.provider='tmdb' THEN m.tmdb_id END AS tmdb_id,m.provider AS metadata_provider,m.tmdb_id AS provider_id,m.season,m.episode,c.title AS matched_title,c.data->>'poster_path' AS poster_path,count(*) OVER() AS total_count,
        (SELECT coalesce(jsonb_agg(jsonb_build_object('library_id',ls.library_id,'source_id',ls.id,'source_name',ls.name,'path',le.source_path,'directory',le.directory_path) ORDER BY ls.id),'[]')
          FROM panelio_media.source_entries le JOIN panelio_media.sources ls ON ls.server_id=le.server_id AND ls.id=le.source_id
          JOIN panelio_media.libraries ll ON ll.server_id=ls.server_id AND ll.id=ls.library_id
          WHERE le.server_id=i.server_id AND le.item_id=i.id AND ls.enabled AND ll.enabled) AS locations
        FROM panelio_media.items i LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id
        LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
        WHERE i.server_id=$1 AND i.available AND ($2='' OR strpos(lower(i.title),lower($2))>0 OR strpos(lower(c.title),lower($2))>0) AND ($3='' OR i.metadata_state=$3) AND ($10::text='' OR m.media_type=$10)
        AND ($4=0 OR EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s
          ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
          WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.library_id=$4 AND s.enabled AND l.enabled))
        AND ($7=0 OR EXISTS(SELECT 1 FROM panelio_media.source_entries fe JOIN panelio_media.sources fs ON fs.server_id=fe.server_id AND fs.id=fe.source_id
            JOIN panelio_media.libraries fl ON fl.server_id=fs.server_id AND fl.id=fs.library_id
            WHERE fe.server_id=i.server_id AND fe.item_id=i.id AND fe.source_id=$7 AND fs.enabled AND fl.enabled AND ($4=0 OR fs.library_id=$4) AND (NOT $8 OR fe.directory_path=$9)))
        AND ($11::integer<0 OR coalesce(m.season,substring(i.title from '(?i)s([0-9]{1,3})e')::integer)=$11)
        ORDER BY `+order+` LIMIT $5 OFFSET $6`, api.serverID, query, state, libraryID, limit, offset, sourceID, hasDirectory, directory, mediaType, season)
	if catalogError(w, err) {
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		for _, item := range items {
			guess := guessMedia(item["title"].(string))
			item["guessed_season"] = guess.Season
			item["guessed_episode"] = guess.Episode
		}
		var total any = int64(0)
		if len(items) > 0 {
			total = items[0]["total_count"]
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset})
	}
}

type catalogPayload struct {
	RunID        int64        `json:"run_id,omitempty"`
	Targeted     bool         `json:"targeted,omitempty"`
	TargetItemID int64        `json:"target_item_id,omitempty"`
	Directory    *string      `json:"directory,omitempty"`
	ScopeName    string       `json:"scope_name,omitempty"`
	Refresh      bool         `json:"refresh,omitempty"`
	Concurrency  int          `json:"concurrency,omitempty"`
	STRM         *strmOptions `json:"strm_export,omitempty"`
	Providers    []string     `json:"providers,omitempty"`
	SourceID     int64        `json:"source_id,omitempty"`
	LibraryID    int64        `json:"library_id,omitempty"`
	ItemID       int64        `json:"item_id,omitempty"`
	TMDBID       int64        `json:"tmdb_id,omitempty"`
	MediaType    string       `json:"media_type,omitempty"`
	Season       *int         `json:"season,omitempty"`
	Episode      *int         `json:"episode,omitempty"`
	Revision     int64        `json:"revision,omitempty"`
}

func enqueueCatalogJob(ctx context.Context, tx pgx.Tx, serverID, actorID int64, kind, scope string, payload catalogPayload) (int64, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.catalog_jobs(server_id,requested_by,kind,scope_key,payload) VALUES($1,$2,$3,$4,$5) RETURNING id`, serverID, actorID, kind, scope, data).Scan(&id)
	if err == nil {
		err = catalogAudit(ctx, tx, serverID, actorID, id, "catalog_job_requested")
	}
	if err == nil {
		err = catalogEvent(ctx, tx, serverID, id, nil, "", "queued", "", "")
	}
	return id, err
}
func (api *mediaAPI) createCatalogJob(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		WorkKey     string   `json:"work_key"`
		ItemID      int64    `json:"item_id"`
		Directory   *string  `json:"directory"`
		Refresh     bool     `json:"refresh"`
		Concurrency *int     `json:"concurrency"`
		Providers   []string `json:"providers"`
		Kind        string   `json:"kind"`
		SourceID    int64    `json:"source_id"`
		LibraryID   int64    `json:"library_id"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.WorkKey != "" && (input.Kind != "scrape" || !workKeyPattern.MatchString(input.WorkKey) || input.LibraryID <= 0 || input.Directory != nil || input.ItemID != 0) {
		writeError(w, 400, "invalid_catalog_job")
		return
	}
	if (input.Kind != "scan_full" && input.Kind != "scan_incremental" && input.Kind != "scrape") || input.SourceID < 0 || input.LibraryID < 0 {
		writeError(w, 400, "invalid_catalog_job")
		return
	}
	if input.ItemID < 0 || (input.Directory != nil && (!validVirtualDirectory(*input.Directory) || input.SourceID == 0)) || (input.Kind != "scrape" && (input.ItemID > 0 || input.Directory != nil || input.Refresh)) {
		writeError(w, 400, "invalid_catalog_job")
		return
	}
	if input.Kind == "scrape" {
		config, _, err := api.scrapingConfig(r.Context())
		if catalogError(w, err) {
			return
		}
		if input.Concurrency == nil {
			input.Concurrency = &config.Concurrency
		}
		if !validScrapeConcurrency(*input.Concurrency) {
			writeError(w, 400, "invalid_scrape_concurrency")
			return
		}
		if input.Providers == nil {
			input.Providers = config.Providers
		}
		if !validMetadataProviders(input.Providers) {
			writeError(w, 400, "invalid_metadata_providers")
			return
		}
		for _, provider := range input.Providers {
			if !api.providerConfigured(provider) {
				writeError(w, 409, provider+"_not_configured")
				return
			}
		}
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	payload := catalogPayload{SourceID: input.SourceID, LibraryID: input.LibraryID, Providers: input.Providers, TargetItemID: input.ItemID, Directory: input.Directory, Refresh: input.Refresh}
	if input.Concurrency != nil {
		payload.Concurrency = *input.Concurrency
	}
	var scope string
	var checkID int64
	var targetIDs []int64
	if input.Kind == "scrape" {
		scope = "library:" + strconv.FormatInt(input.LibraryID, 10)
		err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled FOR SHARE`, api.serverID, input.LibraryID).Scan(&checkID)
		if err == nil && input.SourceID > 0 {
			err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND id=$3 AND enabled FOR SHARE`, api.serverID, input.LibraryID, input.SourceID).Scan(&checkID)
		}
		if err == nil && (input.WorkKey != "" || input.ItemID > 0 || input.Directory != nil || input.SourceID > 0) {
			if input.WorkKey != "" {
				var rows pgx.Rows
				rows, err = tx.Query(ctx, `SELECT DISTINCT item_id FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 AND ($4::bigint=0 OR source_id=$4) ORDER BY item_id`, api.serverID, input.LibraryID, input.WorkKey, input.SourceID)
				if err == nil {
					targetIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64])
				}
				if err == nil && len(targetIDs) == 0 {
					err = pgx.ErrNoRows
				}
				payload.ScopeName = "影视作品"
			} else {
				targetIDs, payload.ScopeName, err = api.targetCatalogItemIDs(ctx, tx, input.LibraryID, input.SourceID, input.Directory, input.ItemID)
			}
			payload.Targeted = true
			sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })
			hash := sha256.Sum256([]byte(fmt.Sprint(input.LibraryID, ":", input.SourceID, ":", targetIDs)))
			scope = "selection:" + hex.EncodeToString(hash[:])
			if payload.ScopeName == "" {
				payload.ScopeName = "来源目录"
				if input.Directory != nil {
					payload.ScopeName = *input.Directory
					if payload.ScopeName == "" {
						payload.ScopeName = "来源根目录"
					}
				}
			}
		}
	} else {
		scope = "source:" + strconv.FormatInt(input.SourceID, 10)
		err = tx.QueryRow(ctx, `SELECT s.id FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
	 WHERE s.server_id=$1 AND s.id=$2 AND s.enabled AND l.enabled FOR SHARE OF s,l`, api.serverID, input.SourceID).Scan(&checkID)
		if err == nil {
			var kind string
			err = tx.QueryRow(ctx, `SELECT kind FROM panelio_media.sources WHERE server_id=$1 AND id=$2`, api.serverID, input.SourceID).Scan(&kind)
			if err == nil && kind == "google_drive" {
				runtime := api.integrationSnapshot()
				if runtime.drive == nil || !runtime.drive.enabled() {
					err = errors.New("Google Drive is not configured")
				}
			}
		}
	}
	var id int64
	if err == nil {
		id, err = enqueueCatalogJob(ctx, tx, api.serverID, user.ID, input.Kind, scope, payload)
		if err == nil && payload.Targeted {
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.scrape_job_items(server_id,job_id,item_id,filename,status,phase,attempt) SELECT $1,$2,id,CASE WHEN storage_kind='google_drive' THEN remote_path ELSE relative_path END,'queued','queued',0 FROM panelio_media.items WHERE server_id=$1 AND id=ANY($3::bigint[])`, api.serverID, id, targetIDs)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 202, map[string]any{"id": id, "status": "queued"})
	}
}
func (api *mediaAPI) listCatalogJobs(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	status := r.URL.Query().Get("status")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	sourceID, validSource := optionalPositiveID(r.URL.Query().Get("source_id"))
	if len(q) > 256 || !validSource {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	if kind != "" && kind != "scan_full" && kind != "scan_incremental" && kind != "scrape" {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	if status != "" && status != "queued" && status != "running" && status != "paused" && status != "completed" && status != "failed" && status != "cancelled" {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	from := ` FROM panelio_media.catalog_jobs j
		LEFT JOIN panelio_media.sources s ON s.server_id=j.server_id AND s.id=(j.payload->>'source_id')::bigint
		LEFT JOIN panelio_media.libraries l ON l.server_id=j.server_id AND l.id=coalesce((j.payload->>'library_id')::bigint,s.library_id)
		WHERE j.server_id=$1 AND ($2='' OR j.kind=$2)
		AND ($3='' OR strpos(lower(coalesce(s.name,'')||' '||coalesce(s.root_path,'')||' '||coalesce(l.name,'')||' '||coalesce(j.payload->>'scope_name','')),lower($3))>0 OR j.id::text=ltrim($3,'#'))
		AND ($4::bigint=0 OR s.id=$4 OR EXISTS(SELECT 1 FROM panelio_media.sources f WHERE f.server_id=j.server_id AND f.id=$4 AND f.library_id=l.id))`
	countRows, err := api.db.Query(ctx, `SELECT j.status,count(*) AS count`+from+` GROUP BY j.status`, api.serverID, kind, q, sourceID)
	if catalogError(w, err) {
		return
	}
	counts, err := pgx.CollectRows(countRows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	var total int64
	for _, count := range counts {
		if status == "" || count["status"] == status {
			total += count["count"].(int64)
		}
	}
	rows, err := api.db.Query(ctx, `SELECT j.id,j.kind,j.payload,j.status,j.attempts,j.result,j.result_code,j.created_at,j.started_at,j.finished_at,j.available_at,
		coalesce(l.name,'') AS library_name,coalesce(s.name,'') AS source_name,coalesce(s.kind,'') AS storage_kind,coalesce(s.root_path,'') AS root_path`+
		from+` AND ($5='' OR j.status=$5) ORDER BY j.id DESC LIMIT $6 OFFSET $7`, api.serverID, kind, q, sourceID, status, limit, offset)
	if catalogError(w, err) {
		return
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"jobs": jobs, "limit": limit, "offset": offset, "total": total, "counts": counts})
	}
}
func (api *mediaAPI) controlCatalogJob(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	switch input.Action {
	case "pause":
		err = tx.QueryRow(ctx, `UPDATE panelio_media.catalog_jobs SET status='paused',owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND status IN ('queued','running') RETURNING id`, api.serverID, id).Scan(&id)
	case "resume", "retry":
		err = tx.QueryRow(ctx, `UPDATE panelio_media.catalog_jobs SET status='queued',attempts=0,available_at=clock_timestamp(),finished_at=NULL,result_code='' WHERE server_id=$1 AND id=$2 AND status=$3 RETURNING id`, api.serverID, id, map[string]string{"resume": "paused", "retry": "failed"}[input.Action]).Scan(&id)
	case "cancel":
		err = tx.QueryRow(ctx, `UPDATE panelio_media.catalog_jobs SET status='cancelled',owner_token=NULL,lease_until=NULL,finished_at=clock_timestamp() WHERE server_id=$1 AND id=$2 AND status IN ('queued','running','paused') RETURNING id`, api.serverID, id).Scan(&id)
	default:
		writeError(w, 400, "invalid_job_action")
		return
	}
	if err == nil {
		phase := map[string]string{"pause": "paused", "resume": "resumed", "retry": "retry_requested", "cancel": "cancelled"}[input.Action]
		err = catalogEvent(ctx, tx, api.serverID, id, nil, "", phase, "", "")
		if err == nil && (input.Action == "pause" || input.Action == "cancel") {
			_, err = tx.Exec(ctx, `UPDATE panelio_media.scrape_job_items SET status='queued',phase=$3,updated_at=clock_timestamp()
				WHERE server_id=$1 AND job_id=$2 AND status IN ('running','queued')`, api.serverID, id, phase)
		}
	}
	if err == nil && input.Action == "cancel" {
		var data []byte
		var payload catalogPayload
		err = tx.QueryRow(ctx, `SELECT payload FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&data)
		if err == nil {
			err = json.Unmarshal(data, &payload)
		}
		if err == nil && payload.ItemID > 0 {
			_, err = tx.Exec(ctx, `UPDATE panelio_media.items i SET metadata_revision=metadata_revision+1,
			metadata_state=CASE WHEN EXISTS(SELECT 1 FROM panelio_media.item_metadata m WHERE m.server_id=i.server_id AND m.item_id=i.id) THEN 'matched' ELSE 'unmatched' END,
			metadata_locked=EXISTS(SELECT 1 FROM panelio_media.item_metadata m WHERE m.server_id=i.server_id AND m.item_id=i.id)
			WHERE server_id=$1 AND id=$2 AND metadata_revision=$3 AND metadata_state='pending'`, api.serverID, payload.ItemID, payload.Revision)
		}
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "catalog_job_controlled")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}

// Keep provider retry times as data, never raw provider bodies or credential URLs.
type providerError struct {
	Code       string
	RetryAfter time.Duration
}

func (api *mediaAPI) catalogSummary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	row, err := api.db.Query(ctx, `SELECT
        (SELECT count(*) FROM panelio_media.libraries WHERE server_id=$1) AS libraries,
        (SELECT count(*) FROM panelio_media.sources WHERE server_id=$1) AS sources,
        (SELECT count(*) FROM panelio_media.items WHERE server_id=$1 AND available AND metadata_state='matched') AS matched,
        (SELECT count(*) FROM panelio_media.items WHERE server_id=$1 AND available AND metadata_state='review') AS review,
        (SELECT count(*) FROM panelio_media.catalog_jobs WHERE server_id=$1 AND kind='scrape' AND status IN ('queued','running')) AS scrape_active,
        (SELECT count(*) FROM panelio_media.catalog_jobs WHERE server_id=$1 AND kind='scrape' AND status='failed') AS scrape_failed,
        (SELECT count(*) FROM panelio_media.catalog_jobs WHERE server_id=$1 AND status IN ('queued','running')) AS jobs_active,
        (SELECT count(*) FROM panelio_media.strm_exports WHERE server_id=$1 AND NOT revoked AND expires_at>clock_timestamp()) AS exports_valid,
        (SELECT count(*) FROM panelio_media.strm_exports WHERE server_id=$1 AND NOT revoked AND expires_at<=clock_timestamp()) AS exports_expired,
        (SELECT count(*) FROM panelio_media.strm_exports WHERE server_id=$1 AND revoked) AS exports_revoked`, api.serverID)
	if catalogError(w, err) {
		return
	}
	counters, err := pgx.CollectOneRow(row, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, counters)
	}
}

func (e *providerError) Error() string { return e.Code }
