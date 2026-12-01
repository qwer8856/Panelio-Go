package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) registerMediaToolsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/organization", api.protect(true, api.organizationReport))
	mux.HandleFunc("GET /api/v1/admin/subtitles", api.protect(true, api.listSubtitles))
	mux.HandleFunc("POST /api/v1/admin/items/{id}/subtitles", api.protect(true, api.uploadSubtitle))
	mux.HandleFunc("DELETE /api/v1/admin/subtitles/{id}", api.protect(true, api.deleteSubtitle))
	mux.HandleFunc("GET /api/v1/items/{id}/subtitles", api.protect(false, api.listSubtitles))
	mux.HandleFunc("GET /api/v1/subtitles/{id}/download", api.protect(false, api.downloadSubtitle))
}
func (api *mediaAPI) organizationReport(w http.ResponseWriter, r *http.Request, user mediaUser) {
	libraryID, valid := optionalPositiveID(r.URL.Query().Get("library_id"))
	if !valid {
		writeError(w, 400, "invalid_library")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	// Provider and identifier together form the identity; matching IDs across providers are unrelated.
	rows, err := api.db.Query(ctx, `SELECT m.provider,m.media_type,m.tmdb_id,coalesce(m.season,-1) AS season,coalesce(m.episode,-1) AS episode,
 max(c.title) AS title,count(*) AS copies,sum(i.size_bytes) AS size_bytes,
 jsonb_agg(jsonb_build_object('id',i.id,'path',CASE WHEN i.storage_kind='google_drive' THEN i.remote_path ELSE i.relative_path END,'storage_kind',i.storage_kind,'size_bytes',i.size_bytes,'modified_at',i.modified_at) ORDER BY i.id) AS files
 FROM panelio_media.item_metadata m JOIN panelio_media.items i ON i.server_id=m.server_id AND i.id=m.item_id
 JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
 WHERE m.server_id=$1 AND i.available AND ($2::bigint=0 OR EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.library_id=$2 AND s.enabled AND l.enabled)) GROUP BY m.provider,m.media_type,m.tmdb_id,m.season,m.episode HAVING count(*)>1
 ORDER BY count(*) DESC LIMIT 100`, api.serverID, libraryID)
	if catalogError(w, err) {
		return
	}
	duplicates, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT m.provider,m.tmdb_id,m.season,max(c.title) AS title,array_agg(DISTINCT m.episode ORDER BY m.episode) AS episodes
 FROM panelio_media.item_metadata m JOIN panelio_media.items i ON i.server_id=m.server_id AND i.id=m.item_id
 JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
 WHERE m.server_id=$1 AND i.available AND m.media_type='tv' AND m.season>0 AND m.episode BETWEEN 1 AND 10000 AND ($2::bigint=0 OR EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.library_id=$2 AND s.enabled AND l.enabled))
 GROUP BY m.provider,m.tmdb_id,m.season ORDER BY m.provider,m.tmdb_id,m.season LIMIT 500`, api.serverID, libraryID)
	if catalogError(w, err) {
		return
	}
	defer rows.Close()
	gaps := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var season int
		var title string
		var provider string
		var episodes []int
		if err = rows.Scan(&provider, &id, &season, &title, &episodes); catalogError(w, err) {
			return
		}
		if len(episodes) == 0 {
			continue
		}
		seen := map[int]bool{}
		for _, n := range episodes {
			seen[n] = true
		}
		missing := []int{}
		for n := 1; n <= episodes[len(episodes)-1]; n++ {
			if !seen[n] {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			gaps = append(gaps, map[string]any{"provider": provider, "tmdb_id": id, "season": season, "title": title, "missing": missing, "through_episode": episodes[len(episodes)-1]})
		}
	}
	if catalogError(w, rows.Err()) {
		return
	}
	writeJSON(w, 200, map[string]any{"duplicates": duplicates, "gaps": gaps, "duplicate_limit": 100, "season_limit": 500, "mode": "read_only", "gap_scope": "through_highest_indexed_episode"})
}
func (api *mediaAPI) listSubtitles(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	itemText := r.PathValue("id")
	if itemText == "" {
		itemText = r.URL.Query().Get("item_id")
	}
	id, ok := optionalPositiveID(itemText)
	if !ok {
		writeError(w, 400, "invalid_item_id")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT s.id,s.item_id,i.title,s.language,s.format,s.name,octet_length(s.content) AS size_bytes,s.created_at
 FROM panelio_media.subtitles s JOIN panelio_media.items i ON i.server_id=s.server_id AND i.id=s.item_id
 WHERE s.server_id=$1 AND i.available AND ($2::bigint=0 OR s.item_id=$2) ORDER BY s.id DESC LIMIT $3 OFFSET $4`, api.serverID, id, limit, offset)
	if catalogError(w, err) {
		return
	}
	subtitles, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"subtitles": subtitles})
	}
}
func (api *mediaAPI) uploadSubtitle(w http.ResponseWriter, r *http.Request, user mediaUser) {
	itemID, ok := requestID(w, r)
	if !ok {
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeError(w, 415, "json_required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	var input struct {
		Name     string `json:"name"`
		Language string `json:"language"`
		Content  string `json:"content"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "invalid_subtitle")
		return
	}
	format := strings.TrimPrefix(strings.ToLower(path.Ext(input.Name)), ".")
	if !validLabel(input.Name) || strings.ContainsAny(input.Name, "/\\") || !validLabel(input.Language) || len(input.Language) > 24 || len(input.Content) == 0 || len(input.Content) > 1<<20 || !utf8.ValidString(input.Content) || strings.ContainsRune(input.Content, 0) || (format != "srt" && format != "vtt" && format != "ass") {
		writeError(w, 400, "invalid_subtitle")
		return
	}
	// Reject arbitrary uploaded text under a subtitle extension.
	if (format == "vtt" && !strings.HasPrefix(strings.TrimPrefix(input.Content, "\ufeff"), "WEBVTT")) || (format == "srt" && !strings.Contains(input.Content, " --> ")) || (format == "ass" && !strings.Contains(input.Content, "[Events]")) {
		writeError(w, 400, "invalid_subtitle")
		return
	}
	checksum := sha256.Sum256([]byte(input.Content))
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	var exists int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.items WHERE server_id=$1 AND id=$2 AND available FOR SHARE`, api.serverID, itemID).Scan(&exists)
	if catalogError(w, err) {
		return
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.subtitles(server_id,item_id,language,format,name,content,checksum,created_by)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(server_id,item_id,checksum) DO UPDATE SET checksum=EXCLUDED.checksum RETURNING id`, api.serverID, itemID, input.Language, format, input.Name, []byte(input.Content), hex.EncodeToString(checksum[:]), user.ID).Scan(&id)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "subtitle_created")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 201, map[string]any{"id": id})
	}
}
func (api *mediaAPI) downloadSubtitle(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var content []byte
	var name, format string
	err := api.db.QueryRow(ctx, `SELECT s.content,s.name,s.format FROM panelio_media.subtitles s JOIN panelio_media.items i ON i.server_id=s.server_id AND i.id=s.item_id WHERE s.server_id=$1 AND s.id=$2 AND i.available`, api.serverID, id).Scan(&content, &name, &format)
	if err == pgx.ErrNoRows {
		writeError(w, 404, "subtitle_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	contentTypes := map[string]string{"srt": "application/x-subrip; charset=utf-8", "vtt": "text/vtt; charset=utf-8", "ass": "text/plain; charset=utf-8"}
	w.Header().Set("Content-Type", contentTypes[format])
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	_, _ = io.Copy(w, bytes.NewReader(content))
}
func (api *mediaAPI) deleteSubtitle(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	result, err := tx.Exec(ctx, `DELETE FROM panelio_media.subtitles WHERE server_id=$1 AND id=$2`, api.serverID, id)
	if err == nil && result.RowsAffected() == 0 {
		writeError(w, 404, "subtitle_not_found")
		return
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "subtitle_deleted")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}
