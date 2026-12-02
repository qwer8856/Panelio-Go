package main

import (
	"context"
	"github.com/jackc/pgx/v5"
	"net/http"
	"strconv"
)

func (api *mediaAPI) scanLibraries(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Kind string `json:"kind"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Kind != "scan_full" && input.Kind != "scan_incremental" {
		writeError(w, 400, "invalid_catalog_job")
		return
	}
	id, ok := optionalPositiveID(r.PathValue("id"))
	if !ok {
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
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, -api.serverID); catalogError(w, err) {
		return
	}
	if id > 0 {
		var exists int64
		err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled FOR SHARE`, api.serverID, id).Scan(&exists)
		if catalogError(w, err) {
			return
		}
	}
	rows, err := tx.Query(ctx, `SELECT s.id,s.kind FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE s.server_id=$1 AND s.enabled AND l.enabled AND s.kind<>'virtual' AND ($2::bigint=0 OR l.id=$2) ORDER BY s.id FOR SHARE OF s,l`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	type source struct {
		ID   int64
		Kind string
	}
	sources, err := pgx.CollectRows(rows, pgx.RowToStructByPos[source])
	if catalogError(w, err) {
		return
	}
	jobs := []int64{}
	existing := 0
	for _, s := range sources {
		if s.Kind == "google_drive" {
			d := api.integrationSnapshot().drive
			if d == nil || !d.enabled() {
				writeError(w, 409, "google_drive_not_configured")
				return
			}
		}
		var active bool
		scope := "source:" + strconv.FormatInt(s.ID, 10)
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.catalog_jobs WHERE server_id=$1 AND scope_key=$2 AND kind IN ('scan_full','scan_incremental') AND status IN ('queued','running','paused'))`, api.serverID, scope).Scan(&active)
		if catalogError(w, err) {
			return
		}
		if active {
			existing++
			continue
		}
		jobID, e := enqueueCatalogJob(ctx, tx, api.serverID, user.ID, input.Kind, scope, catalogPayload{SourceID: s.ID, LibraryID: id})
		if catalogError(w, e) {
			return
		}
		jobs = append(jobs, jobID)
	}
	if catalogError(w, tx.Commit(ctx)) {
		return
	}
	writeJSON(w, 202, map[string]any{"jobs": jobs, "queued": len(jobs), "already_active": existing, "sources": len(sources)})
}

func libraryCollectionID(id int64) string { return "library-" + strconv.FormatInt(id, 10) }
func (api *mediaAPI) embyLibrary(ctx context.Context, id int64) (map[string]any, error) {
	var name, kind string
	var count, revision int64
	var hasCover bool
	err := api.db.QueryRow(ctx, `SELECT l.name,l.media_type,count(DISTINCT i.id),l.revision,(l.cover_content IS NOT NULL OR l.cover_url<>'') FROM panelio_media.libraries l LEFT JOIN panelio_media.sources s ON s.server_id=l.server_id AND s.library_id=l.id AND s.enabled LEFT JOIN panelio_media.source_entries e ON e.server_id=s.server_id AND e.source_id=s.id LEFT JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id AND i.available WHERE l.server_id=$1 AND l.id=$2 AND l.enabled GROUP BY l.id`, api.serverID, id).Scan(&name, &kind, &count, &revision, &hasCover)
	dto := map[string]any{"Id": libraryCollectionID(id), "Name": name, "ServerId": embyUUID(api.serverID), "Type": "CollectionFolder", "CollectionType": map[string]string{"movie": "movies", "tv": "tvshows", "mixed": "mixed"}[kind], "IsFolder": true, "ChildCount": count}
	if hasCover {
		dto["ImageTags"] = map[string]string{"Primary": strconv.FormatInt(revision, 10)}
	}
	return dto, err
}
