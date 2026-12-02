package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

type driveCatalogEntry struct {
	ID, Name, RelativePath, MD5 string
	Size                        int64
	Modified                    time.Time
}

func safeDriveSegment(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "/", "_"), "\\", "_")
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '_'
		}
		return r
	}, value)
	value = strings.TrimSpace(value)
	if value == "" || value == "." || value == ".." {
		return "unnamed"
	}
	return value
}

func driveMediaType(name string) bool {
	return mediaContentTypes[strings.ToLower(path.Ext(name))] != ""
}

func collectDriveCatalog(ctx context.Context, drive *driveClient, root string) ([]driveCatalogEntry, error) {
	entries := []driveCatalogEntry{}
	err := walkDriveCatalog(ctx, drive, root, func(entry driveCatalogEntry) error { entries = append(entries, entry); return nil })
	return entries, err
}

func walkDriveCatalog(ctx context.Context, drive *driveClient, root string, emit func(driveCatalogEntry) error) error {
	if root == "" {
		root = drive.folderID
	}
	if root == "" {
		root = "root"
	}
	if root != "root" && !googleFileIDPattern.MatchString(root) {
		return scanFailure("source_directory_invalid", "read_root", root, nil)
	}
	rootInfo, err := drive.folderInfo(ctx, root)
	if err != nil {
		return scanFailure("", "read_root", root, err)
	}
	root = rootInfo.ID
	type folder struct {
		id, display string
	}
	queue := []folder{{id: root}}
	visited := map[string]bool{root: true}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return scanFailure("", "read_directory", queue[0].id, err)
		}
		current := queue[0]
		queue[0] = folder{}
		queue = queue[1:]
		token := ""
		tokens := map[string]bool{}
		for {
			files, next, err := drive.listFilesInSpace(ctx, current.id, rootInfo.DriveID, "", token)
			if err != nil {
				return scanFailure("", "read_directory", current.id, err)
			}
			for _, file := range files {
				if file.MimeType == "application/vnd.google-apps.folder" {
					if !visited[file.ID] {
						visited[file.ID] = true
						queue = append(queue, folder{file.ID, path.Join(current.display, safeDriveSegment(file.Name))})
					}
					continue
				}
				if !driveMediaType(file.Name) {
					continue
				}
				modified := time.Now().UTC()
				if ns := driveModifiedNS(file); ns > 0 {
					modified = time.Unix(0, ns).UTC()
				}
				if err := emit(driveCatalogEntry{ID: file.ID, Name: strings.TrimSuffix(path.Base(file.Name), path.Ext(file.Name)), RelativePath: path.Join(current.display, safeDriveSegment(file.Name)), MD5: strings.ToLower(file.MD5), Size: file.Size, Modified: modified}); err != nil {
					return scanFailure("", "stage_files", current.id, err)
				}
			}
			if next == "" {
				break
			}
			if tokens[next] {
				return scanFailure("drive_pagination_loop", "read_directory", current.id, nil)
			}
			tokens[next] = true
			token = next
		}
	}
	return nil
}

func scanDriveSource(ctx context.Context, tx pgx.Tx, serverID, sourceID int64, drive *driveClient) (scanResult, error) {
	var result scanResult
	var err error
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", -serverID); err != nil {
		return result, err
	}
	var root string
	if err := tx.QueryRow(ctx, `SELECT s.root_path FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
	 WHERE s.server_id=$1 AND s.id=$2 AND s.enabled AND l.enabled AND s.kind='google_drive' FOR UPDATE OF s,l`, serverID, sourceID).Scan(&root); err != nil {
		return result, err
	}
	if _, err = tx.Exec(ctx, `CREATE TEMP TABLE IF NOT EXISTS drive_catalog_stage(file_id text PRIMARY KEY,title text NOT NULL,path text NOT NULL,size_bytes bigint NOT NULL,modified_at timestamptz NOT NULL,md5 text NOT NULL) ON COMMIT DROP; TRUNCATE drive_catalog_stage`); err != nil {
		return result, err
	}
	batch := &pgx.Batch{}
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		err := tx.SendBatch(ctx, batch).Close()
		batch = &pgx.Batch{}
		return err
	}
	err = walkDriveCatalog(ctx, drive, root, func(entry driveCatalogEntry) error {
		batch.Queue(`INSERT INTO drive_catalog_stage VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(file_id) DO UPDATE SET title=EXCLUDED.title,path=EXCLUDED.path,size_bytes=EXCLUDED.size_bytes,modified_at=EXCLUDED.modified_at,md5=EXCLUDED.md5`, entry.ID, entry.Name, entry.RelativePath, entry.Size, entry.Modified, entry.MD5)
		if batch.Len() >= 256 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	if err = flush(); err != nil {
		return result, err
	}
	err = tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE i.id IS NULL),count(*) FILTER(WHERE i.id IS NOT NULL AND (i.title<>s.title OR i.size_bytes<>s.size_bytes OR i.modified_at<>s.modified_at OR i.remote_md5<>s.md5)),count(*) FILTER(WHERE i.id IS NOT NULL AND i.title=s.title AND i.size_bytes=s.size_bytes AND i.modified_at=s.modified_at AND i.remote_md5=s.md5)
	 FROM drive_catalog_stage s LEFT JOIN panelio_media.items i ON i.server_id=$1 AND i.storage_kind='google_drive' AND i.remote_file_id=s.file_id`, serverID).Scan(&result.Seen, &result.Added, &result.Changed, &result.Unchanged)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.items(server_id,relative_path,title,size_bytes,modified_at,storage_kind,remote_file_id,remote_md5,remote_path)
	 SELECT $1,'/@drive/'||file_id,title,size_bytes,modified_at,'google_drive',file_id,md5,path FROM drive_catalog_stage
	 ON CONFLICT(server_id,remote_file_id) WHERE storage_kind='google_drive' DO UPDATE SET relative_path=EXCLUDED.relative_path,title=EXCLUDED.title,size_bytes=EXCLUDED.size_bytes,modified_at=EXCLUDED.modified_at,remote_md5=EXCLUDED.remote_md5,remote_path=EXCLUDED.remote_path,available=true`, serverID)
	if err != nil {
		return result, err
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM panelio_media.source_entries e JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id WHERE e.server_id=$1 AND e.source_id=$2 AND NOT EXISTS(SELECT 1 FROM drive_catalog_stage s WHERE s.file_id=i.remote_file_id)`, serverID, sourceID).Scan(&result.Missing); err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.source_entries e USING panelio_media.items i WHERE e.server_id=$1 AND e.source_id=$2 AND i.server_id=e.server_id AND i.id=e.item_id AND i.storage_kind='google_drive' AND NOT EXISTS(SELECT 1 FROM drive_catalog_stage s WHERE s.file_id=i.remote_file_id)`, serverID, sourceID)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.source_entries(server_id,source_id,item_id,source_path) SELECT $1,$2,i.id,s.path FROM drive_catalog_stage s JOIN panelio_media.items i ON i.server_id=$1 AND i.storage_kind='google_drive' AND i.remote_file_id=s.file_id ON CONFLICT(server_id,source_id,item_id) DO UPDATE SET source_path=EXCLUDED.source_path`, serverID, sourceID)
	if err != nil {
		return result, err
	}
	if err = refreshAvailability(ctx, tx, serverID); err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.sources SET last_scan_at=clock_timestamp(),last_full_scan_at=clock_timestamp() WHERE server_id=$1 AND id=$2`, serverID, sourceID)
	return result, err
}

func (api *mediaAPI) streamDriveItem(w http.ResponseWriter, r *http.Request, user mediaUser, itemID int64) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()
	runtime := api.integrationSnapshot()
	if runtime.drive == nil || !runtime.drive.enabled() {
		writeError(w, http.StatusServiceUnavailable, "google_drive_not_configured")
		return
	}
	var remoteID string
	var itemName string
	var storedSize int64
	err := api.db.QueryRow(ctx, `SELECT remote_file_id,title,size_bytes FROM panelio_media.items WHERE server_id=$1 AND id=$2 AND available AND storage_kind='google_drive'`, api.serverID, itemID).Scan(&remoteID, &itemName, &storedSize)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "media_unavailable")
		return
	}
	if catalogError(w, err) {
		return
	}
	remote, err := runtime.drive.getFile(ctx, remoteID)
	if err != nil {
		writeError(w, 502, "google_drive_stream_unavailable")
		return
	}
	if remote.Size != storedSize {
		_, _ = api.db.Exec(ctx, `UPDATE panelio_media.items SET size_bytes=$3,modified_at=$4,remote_md5=$5 WHERE server_id=$1 AND id=$2`, api.serverID, itemID, remote.Size, remote.Modified, strings.ToLower(remote.MD5))
	}
	size := remote.Size
	if size < 0 {
		writeError(w, 502, "google_drive_stream_unavailable")
		return
	}
	ext := strings.ToLower(path.Ext(remote.Name))
	contentType := mediaContentTypes[ext]
	if contentType == "" {
		writeError(w, 415, "unsupported_media_type")
		return
	}
	start, end := int64(0), size-1
	partial := false
	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		var rangeErr error
		start, end, rangeErr = parseSingleRange(rangeHeader, size)
		if rangeErr != nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			writeError(w, 416, "invalid_range")
			return
		}
		partial = true
	}
	length := int64(0)
	if size > 0 && end >= start {
		length = end - start + 1
	}
	var stop func()
	if r.Method == http.MethodGet && length > 0 {
		stop, err = api.beginStream(r, user, itemID)
		if err != nil {
			if errors.Is(err, errStreamLimit) {
				w.Header().Set("Retry-After", "10")
				writeError(w, 429, "stream_concurrency_limited")
			} else {
				writeError(w, 503, "traffic_recording_unavailable")
			}
			return
		}
		defer stop()
	}
	config, _, configErr := api.playbackConfig(ctx)
	if configErr != nil {
		writeError(w, 503, "playback_config_unavailable")
		return
	}
	api.autoProbe(r.Context(), itemID)
	chunkEndFor := func(offset int64) int64 { return min(end, (offset/(8<<20)+1)*(8<<20)-1) }
	var firstBody io.ReadCloser
	if r.Method == http.MethodGet && length > 0 {
		firstBody, err = api.driveRange(ctx, runtime.drive, remote, start, chunkEndFor(start), config)
		if err != nil {
			writeError(w, 502, "google_drive_stream_unavailable")
			return
		}
		defer firstBody.Close()
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": path.Base(remote.Name)}))
	w.Header().Set("Cache-Control", "private, no-store")
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	if r.Method == http.MethodHead || length == 0 {
		return
	}
	for offset := start; offset <= end; {
		chunkEnd := chunkEndFor(offset)
		body := firstBody
		var readErr error
		if offset != start {
			body, readErr = api.driveRange(ctx, runtime.drive, remote, offset, chunkEnd, config)
		}
		if readErr != nil {
			if requestObservation(r) != nil {
				api.recordSystemLog(context.Background(), "warning", "google_drive", "stream_upstream_failed")
			}
			return
		}
		copied, copyErr := io.CopyN(w, body, chunkEnd-offset+1)
		closeErr := body.Close()
		if copyErr != nil || closeErr != nil || copied != chunkEnd-offset+1 {
			return
		}
		offset = chunkEnd + 1
	}
}

func parseSingleRange(header string, size int64) (int64, int64, error) {
	if size <= 0 || !strings.HasPrefix(header, "bytes=") || strings.Contains(header[6:], ",") {
		return 0, 0, errors.New("unsupported range")
	}
	parts := strings.SplitN(header[6:], "-", 2)
	if len(parts) != 2 {
		return 0, 0, errors.New("invalid range")
	}
	if parts[0] == "" {
		suffix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, errors.New("invalid suffix range")
		}
		if suffix > size {
			suffix = size
		}
		return size - suffix, size - 1, nil
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, errors.New("invalid range start")
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return 0, 0, errors.New("invalid range end")
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, nil
}

func (api *mediaAPI) driveItemSourceAllowed(ctx context.Context, user mediaUser, itemID int64) bool {
	var allowed bool
	err := api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=$1 AND e.item_id=$2 AND s.enabled AND l.enabled AND l.server_id=$3)`, api.serverID, itemID, user.ServerID).Scan(&allowed)
	return err == nil && allowed
}
