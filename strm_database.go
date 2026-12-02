package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Generation and completion share a transaction. A paused or replaced worker cannot publish files.
func (api *mediaAPI) finishSTRMGeneration(ctx context.Context, job *catalogJob) error {
	input := job.Payload.STRM
	if input == nil || !input.Store || input.LibraryID != job.Payload.LibraryID {
		return &providerError{Code: "invalid_strm_export"}
	}
	key := api.integrationSnapshot().transferKey
	if len(key) != 32 {
		return &providerError{Code: "strm_encryption_not_configured"}
	}
	publicURL := api.playbackPublicAddress(ctx)
	if publicURL == "" {
		return &providerError{Code: "strm_not_configured"}
	}
	if err := api.recordCatalogOutput(ctx, job, []catalogOutputEvent{{Phase: "strm_preparing"}}); err != nil {
		return err
	}
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	var actor int64
	err = tx.QueryRow(ctx, `SELECT j.requested_by FROM panelio_media.catalog_jobs j
 JOIN panelio_media.users a ON a.server_id=j.server_id AND a.id=j.requested_by
 JOIN panelio_media.users u ON u.server_id=j.server_id AND u.id=$3
 JOIN panelio_media.libraries l ON l.server_id=j.server_id AND l.id=$4
 WHERE j.server_id=$1 AND j.id=$2 AND a.is_admin AND NOT a.disabled AND (a.valid_until IS NULL OR a.valid_until>clock_timestamp())
 AND NOT u.is_admin AND NOT u.disabled AND (u.valid_until IS NULL OR u.valid_until>clock_timestamp()) AND l.enabled FOR SHARE OF a,u,l`, api.serverID, job.ID, input.UserID, input.LibraryID).Scan(&actor)
	if err != nil {
		return &providerError{Code: "strm_account_or_library_unavailable"}
	}
	rows, err := tx.Query(ctx, `SELECT i.id,coalesce(c.title,i.title),m.media_type,m.season,m.episode,loc.source_id,loc.name,loc.directory_path,
 i.storage_kind,i.relative_path,loc.root_path,loc.source_path,
 CASE WHEN $3 THEN c.data END,CASE WHEN $3 THEN m.episode_data END
 FROM panelio_media.items i
 LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id
 LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
 JOIN LATERAL (SELECT e.source_id,s.name,s.root_path,e.source_path,e.directory_path FROM panelio_media.source_entries e
 JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
 WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.enabled AND s.library_id=$2 ORDER BY s.id LIMIT 1) loc ON true
 WHERE i.server_id=$1 AND i.available
 ORDER BY i.id LIMIT 10001`, api.serverID, input.LibraryID, input.IncludeNFO)
	if err != nil {
		return err
	}
	type file struct {
		id        int64
		source    int64
		directory string
		name      string
		logPath   string
		nfo       []byte
	}
	var files []file
	total := 0
	for rows.Next() {
		var id int64
		var source int64
		var sourceName, directory string
		var storageKind, relative, sourceRoot, sourcePath string
		var title string
		var kind *string
		var season, episode *int
		var doc, ep []byte
		if err = rows.Scan(&id, &title, &kind, &season, &episode, &source, &sourceName, &directory, &storageKind, &relative, &sourceRoot, &sourcePath, &doc, &ep); err != nil {
			break
		}
		directory = strmDirectory(sourceName, source, directory)
		item := file{id: id, source: source, directory: directory, name: path.Join(directory, strmFileName(title, id)), logPath: api.catalogLogPath(storageKind, relative, sourceName, sourceRoot, sourcePath)}
		if kind != nil && len(doc) > 0 {
			item.nfo, err = strmNFO(*kind, season, episode, doc, ep)
			if err != nil {
				break
			}
		}
		total += len(item.nfo)
		if total > 16*1024*1024 {
			err = &providerError{Code: "strm_metadata_too_large"}
			break
		}
		files = append(files, item)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return &providerError{Code: "strm_library_empty"}
	}
	if len(files) > 10000 {
		return &providerError{Code: "strm_export_too_large"}
	}
	// Publish preparation independently; success remains atomic with stored files.
	if err = tx.Rollback(ctx); err != nil {
		return err
	}
	for start := 0; start < len(files); start += 64 {
		end := min(start+64, len(files))
		events := make([]catalogOutputEvent, 0, end-start)
		for i := start; i < end; i++ {
			item := &files[i]
			events = append(events, catalogOutputEvent{ItemID: &item.id, Source: item.logPath, Destination: item.name, Phase: "strm_file_preparing"})
		}
		if err = api.recordCatalogOutput(ctx, job, events); err != nil {
			return err
		}
	}
	tx, err = api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT j.requested_by FROM panelio_media.catalog_jobs j
		JOIN panelio_media.users a ON a.server_id=j.server_id AND a.id=j.requested_by
		JOIN panelio_media.users u ON u.server_id=j.server_id AND u.id=$3
		JOIN panelio_media.libraries l ON l.server_id=j.server_id AND l.id=$4
		WHERE j.server_id=$1 AND j.id=$2 AND a.is_admin AND NOT a.disabled AND (a.valid_until IS NULL OR a.valid_until>clock_timestamp())
		AND NOT u.is_admin AND NOT u.disabled AND (u.valid_until IS NULL OR u.valid_until>clock_timestamp()) AND l.enabled FOR SHARE OF a,u,l`, api.serverID, job.ID, input.UserID, input.LibraryID).Scan(&actor)
	if err != nil {
		return &providerError{Code: "strm_account_or_library_unavailable"}
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	expires := time.Now().UTC().Add(time.Duration(input.Days) * 24 * time.Hour)
	var exportID int64
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.strm_exports(server_id,library_id,user_id,token_hash,expires_at,job_id,generated_count,stored_in_database)
 VALUES($1,$2,$3,$4,$5,$6,$7,true) RETURNING id`, api.serverID, input.LibraryID, input.UserID, hash[:], expires, job.ID, len(files)).Scan(&exportID)
	if err != nil {
		return err
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"panelio_media", "strm_files"}, []string{"server_id", "export_id", "item_id", "filename", "encrypted_content", "nfo", "source_id", "directory_path"}, pgx.CopyFromSlice(len(files), func(i int) ([]any, error) {
		item := files[i]
		content := fmt.Sprintf("%s/api/v1/strm/%d/%d/stream?key=%s\n", publicURL, exportID, item.id, token)
		encrypted, e := encryptIntegrationConfig(key, []byte(content), fmt.Sprintf("%d:strm:%d:%d", api.serverID, exportID, item.id))
		if e != nil {
			return nil, e
		}
		var nfo any
		if len(item.nfo) > 0 {
			nfo = string(item.nfo)
		}
		return []any{api.serverID, exportID, item.id, item.name, encrypted, nfo, item.source, item.directory}, nil
	}))
	if err != nil {
		return err
	}
	outputEvents := make([]catalogOutputEvent, 0, len(files)*2)
	for i := range files {
		item := &files[i]
		destination := fmt.Sprintf("STRM 导出 #%d/%s", exportID, item.name)
		outputEvents = append(outputEvents, catalogOutputEvent{ItemID: &item.id, Source: item.logPath, Destination: destination, Phase: "strm_saved"})
		if len(item.nfo) > 0 {
			outputEvents = append(outputEvents, catalogOutputEvent{ItemID: &item.id, Source: item.logPath, Destination: strings.TrimSuffix(destination, ".strm") + ".nfo", Phase: "nfo_saved"})
		}
	}
	if err = copyCatalogOutputEvents(ctx, tx, api.serverID, job.ID, outputEvents); err != nil {
		return err
	}
	if err = catalogAudit(ctx, tx, api.serverID, actor, exportID, "strm_export_created"); err != nil {
		return err
	}
	result := struct {
		scrapeResult
		ExportID  int64 `json:"export_id"`
		Generated int   `json:"generated"`
	}{job.Result, exportID, len(files)}
	if err = api.finishCatalogJob(ctx, tx, job, result); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (api *mediaAPI) listSTRMFiles(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	directory := r.URL.Query().Get("directory")
	filterDirectory := r.URL.Query().Has("directory")
	if !validVirtualDirectory(directory) {
		writeError(w, 400, "invalid_catalog_folder")
		return
	}
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var valid int64
	err := api.db.QueryRow(ctx, `SELECT id FROM panelio_media.strm_exports WHERE server_id=$1 AND id=$2 AND stored_in_database`, api.serverID, id).Scan(&valid)
	if catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT f.item_id,f.filename,f.directory_path,f.source_id,f.nfo IS NOT NULL AS has_nfo,i.metadata_state
 FROM panelio_media.strm_files f JOIN panelio_media.items i ON i.server_id=f.server_id AND i.id=f.item_id
 WHERE f.server_id=$1 AND f.export_id=$2 AND (NOT $5 OR f.directory_path=$6) ORDER BY f.filename,f.item_id LIMIT $3 OFFSET $4`, api.serverID, id, limit, offset, filterDirectory, directory)
	if catalogError(w, err) {
		return
	}
	files, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	folderRows, err := api.db.Query(ctx, `SELECT directory_path,count(*) FROM panelio_media.strm_files WHERE server_id=$1 AND export_id=$2 GROUP BY directory_path`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	counts, err := collectFolderCounts(folderRows)
	if catalogError(w, err) {
		return
	}
	total := 0
	if filterDirectory {
		total = counts[directory][0]
	} else {
		for _, count := range counts {
			total += count[0]
		}
	}
	writeJSON(w, 200, map[string]any{"files": files, "limit": limit, "offset": offset, "directory": directory, "folders": childFolders(directory, counts), "total": total})
}

func (api *mediaAPI) downloadStoredSTRM(w http.ResponseWriter, r *http.Request, user mediaUser) {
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
	var expires time.Time
	err = tx.QueryRow(ctx, `SELECT x.expires_at FROM panelio_media.strm_exports x
 JOIN panelio_media.users u ON u.server_id=x.server_id AND u.id=x.user_id
 JOIN panelio_media.libraries l ON l.server_id=x.server_id AND l.id=x.library_id
 WHERE x.server_id=$1 AND x.id=$2 AND x.stored_in_database AND NOT x.revoked AND x.expires_at>clock_timestamp()
 AND NOT u.is_admin AND NOT u.disabled AND (u.valid_until IS NULL OR u.valid_until>clock_timestamp()) AND l.enabled FOR SHARE OF x,u,l`, api.serverID, id).Scan(&expires)
	if catalogError(w, err) {
		return
	}
	rows, err := tx.Query(ctx, `SELECT item_id,filename,encrypted_content,nfo FROM panelio_media.strm_files WHERE server_id=$1 AND export_id=$2 ORDER BY item_id`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	nfoCount := 0
	key := api.integrationSnapshot().transferKey
	for rows.Next() {
		var itemID int64
		var filename string
		var encrypted []byte
		var nfo *string
		if err = rows.Scan(&itemID, &filename, &encrypted, &nfo); err != nil {
			break
		}
		var plain []byte
		plain, err = decryptIntegrationConfig(key, encrypted, fmt.Sprintf("%d:strm:%d:%d", api.serverID, id, itemID))
		if err != nil {
			break
		}
		file, e := archive.Create(filename)
		if e != nil {
			err = e
			break
		}
		if _, err = file.Write(plain); err != nil {
			break
		}
		if nfo != nil {
			file, e = archive.Create(strings.TrimSuffix(filename, ".strm") + ".nfo")
			if e != nil {
				err = e
				break
			}
			if _, err = file.Write([]byte(*nfo)); err != nil {
				break
			}
			nfoCount++
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if e := archive.Close(); err == nil {
		err = e
	}
	if err != nil {
		writeError(w, 503, "strm_content_unavailable")
		return
	}
	if catalogError(w, tx.Commit(ctx)) {
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="panelio-strm-%d.zip"`, id))
	w.Header().Set("X-Panelio-STRM-Expires", expires.Format(time.RFC3339))
	w.Header().Set("X-Panelio-STRM-NFO-Count", strconv.Itoa(nfoCount))
	w.Header().Set("Content-Length", strconv.Itoa(output.Len()))
	_, _ = w.Write(output.Bytes())
}
