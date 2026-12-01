package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type organizedSettings struct {
	Enabled      bool   `json:"enabled"`
	Directory    string `json:"directory"`
	FolderID     string `json:"folder_id"`
	Concurrency  int    `json:"concurrency"`
	QuietSeconds int    `json:"quiet_seconds"`
}

func validOrganizedSettings(c organizedSettings) bool {
	return validSourcePath(c.Directory) && len(c.Directory) <= 512 && (c.FolderID == "" || googleFileIDPattern.MatchString(c.FolderID)) && c.Concurrency >= 1 && c.Concurrency <= 64 && c.QuietSeconds >= 5 && c.QuietSeconds <= 3600
}
func (api *mediaAPI) organizedConfig(ctx context.Context) (organizedSettings, int64, error) {
	c := organizedSettings{Directory: ".", Concurrency: 4, QuietSeconds: 60}
	revision, err := api.readModule(ctx, "upload", &c)
	return c, revision, err
}
func (api *mediaAPI) organizedReady(w http.ResponseWriter) bool {
	if api.organizedRoot == nil {
		writeError(w, 409, "organized_root_unavailable")
		return false
	}
	rt := api.integrationSnapshot()
	if rt.drive == nil || !rt.drive.enabled() {
		writeError(w, 409, "google_drive_not_configured")
		return false
	}
	if len(rt.transferKey) != 32 {
		writeError(w, 409, "storage_config_key_required")
		return false
	}
	return true
}
func (api *mediaAPI) organizedStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	c, rev, err := api.organizedConfig(r.Context())
	if catalogError(w, err) {
		return
	}
	counts := map[string]int64{}
	rows, err := api.db.Query(r.Context(), `SELECT status,count(*) FROM panelio_media.storage_jobs WHERE server_id=$1 AND kind='organized_upload' GROUP BY status`, api.serverID)
	if catalogError(w, err) {
		return
	}
	for rows.Next() {
		var state string
		var n int64
		if err = rows.Scan(&state, &n); err != nil {
			break
		}
		counts[state] = n
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"data": c, "revision": rev, "root_available": api.organizedRoot != nil, "root_path": os.Getenv("PANELIO_MEDIA_ORGANIZED_ROOT"), "counts": counts})
}

type organizedScanResult struct {
	Seen      int  `json:"seen"`
	Queued    int  `json:"queued"`
	Waiting   int  `json:"waiting"`
	Existing  int  `json:"existing"`
	Truncated bool `json:"truncated"`
}

func (api *mediaAPI) scanOrganizedAPI(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.organizedReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	result, err := api.enqueueOrganized(ctx, user.ID, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, 409, "organized_directory_unavailable")
		} else {
			integrationError(w, err)
		}
		return
	}
	writeJSON(w, 202, result)
}
func organizedFile(name string) bool {
	ext := strings.ToLower(path.Ext(name))
	if mediaContentTypes[ext] != "" {
		return true
	}
	switch ext {
	case ".nfo", ".jpg", ".jpeg", ".png", ".webp", ".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx":
		return true
	}
	return false
}
func (api *mediaAPI) pollOrganized(ctx context.Context) error {
	c, _, err := api.organizedConfig(ctx)
	if err != nil || !c.Enabled {
		return err
	}
	_, err = api.enqueueOrganized(ctx, 0, true)
	return err
}
func (api *mediaAPI) enqueueOrganized(ctx context.Context, actor int64, automatic bool) (result organizedScanResult, err error) {
	c, revision, err := api.organizedConfig(ctx)
	if err != nil || automatic && !c.Enabled {
		return result, err
	}
	runtime := api.integrationSnapshot()
	if api.organizedRoot == nil || runtime.drive == nil || !runtime.drive.enabled() || len(runtime.transferKey) != 32 {
		return result, errors.New("organized upload is not configured")
	}
	source, err := api.organizedRoot.OpenRoot(c.Directory)
	if err != nil {
		return result, err
	}
	defer source.Close()
	target := c.FolderID
	if target == "" {
		target = runtime.drive.folderID
	}
	folder, err := runtime.drive.folderInfo(ctx, target)
	if err != nil {
		return result, err
	}
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('organized-scan:'||$1::bigint::text,0))`, api.serverID); err != nil {
		return result, err
	}
	var savedRev int64
	var savedActor int64
	err = tx.QueryRow(ctx, `SELECT revision,updated_by FROM panelio_media.module_settings WHERE server_id=$1 AND module='upload' FOR SHARE`, api.serverID).Scan(&savedRev, &savedActor)
	if errors.Is(err, pgx.ErrNoRows) {
		savedRev = 0
		err = nil
	}
	if err != nil {
		return result, err
	}
	if savedRev != revision {
		return result, errors.New("upload configuration changed during scan")
	}
	if automatic {
		actor = savedActor
	}
	if actor <= 0 {
		return result, errors.New("upload configuration is not saved")
	}
	var integrationRevision int64
	if err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR SHARE`, api.serverID).Scan(&integrationRevision); err != nil {
		return result, err
	}
	if integrationRevision != runtime.revision {
		return result, errors.New("storage configuration changed during scan")
	}
	visited := 0
	err = fs.WalkDir(source.FS(), ".", func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		visited++
		if visited > 10000 {
			result.Truncated = true
			return fs.SkipAll
		}
		if relative != "." && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !organizedFile(relative) {
			return nil
		}
		info, e := entry.Info()
		if e != nil {
			return e
		}
		full := path.Join(c.Directory, relative)
		if !validTransferPath(full) || info.Size() <= 0 || info.Size() > 1<<50 {
			return nil
		}
		result.Seen++
		var stable bool
		e = tx.QueryRow(ctx, `INSERT INTO panelio_media.organized_candidates(server_id,source_path,size_bytes,modified_ns) VALUES($1,$2,$3,$4)
 ON CONFLICT(server_id,source_path) DO UPDATE SET size_bytes=EXCLUDED.size_bytes,modified_ns=EXCLUDED.modified_ns,
 stable_since=CASE WHEN organized_candidates.size_bytes=EXCLUDED.size_bytes AND organized_candidates.modified_ns=EXCLUDED.modified_ns THEN organized_candidates.stable_since ELSE clock_timestamp() END
 RETURNING stable_since<=clock_timestamp()-$5*interval '1 second'`, api.serverID, full, info.Size(), info.ModTime().UnixNano(), c.QuietSeconds).Scan(&stable)
		if e != nil {
			return e
		}
		if !stable || time.Since(info.ModTime()) < time.Duration(c.QuietSeconds)*time.Second {
			result.Waiting++
			return nil
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%d:%d", folder.ID, full, info.Size(), info.ModTime().UnixNano())))
		tag, e := tx.Exec(ctx, `INSERT INTO panelio_media.storage_jobs(server_id,kind,source_key,source_relative_path,target_relative_path,file_name,google_parent_id,size_bytes,source_modified_ns,requested_by)
 VALUES($1,'organized_upload',$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(server_id,kind,source_key) DO NOTHING`, api.serverID, hex.EncodeToString(sum[:]), full, relative, path.Base(relative), folder.ID, info.Size(), info.ModTime().UnixNano(), actor)
		if e != nil {
			return e
		}
		if tag.RowsAffected() == 1 {
			result.Queued++
		} else {
			result.Existing++
		}
		if result.Queued >= 500 {
			result.Truncated = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	err = tx.Commit(ctx)
	return result, err
}

func (api *mediaAPI) uploadOrganized(ctx context.Context, job *storageJob, runtime integrationRuntime) error {
	if api.organizedRoot == nil || runtime.drive == nil || !runtime.drive.enabled() {
		return errors.New("organized upload source is not configured")
	}
	if !validTransferPath(job.TargetRelativePath) {
		return errors.New("invalid organized upload destination path")
	}
	parent := job.ParentID
	if directory := path.Dir(job.TargetRelativePath); directory != "." {
		for _, name := range strings.Split(directory, "/") {
			var err error
			parent, err = api.ensureUploadFolder(ctx, runtime.drive, parent, name)
			if err != nil {
				return err
			}
		}
	}
	job.ParentID = parent
	return api.uploadLocalFile(ctx, job, runtime, api.organizedRoot)
}
func (api *mediaAPI) ensureUploadFolder(ctx context.Context, d *driveClient, parent, name string) (string, error) {
	for {
		tx, err := api.db.Begin(ctx)
		if err != nil {
			return "", err
		}
		var locked bool
		err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, fmt.Sprintf("drive-directory:%d:%s:%s", api.serverID, parent, name)).Scan(&locked)
		if err != nil {
			tx.Rollback(ctx)
			return "", err
		}
		if !locked {
			tx.Rollback(ctx)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		id, err := d.ensureFolder(ctx, parent, name)
		if err != nil {
			tx.Rollback(ctx)
			return "", err
		}
		err = tx.Commit(ctx)
		return id, err
	}
}
func (api *mediaAPI) runStoragePool(ctx context.Context) {
	done := make(chan struct{}, 66)
	active := 0
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		c, _, err := api.organizedConfig(ctx)
		if err == nil {
			for active < c.Concurrency+2 && ctx.Err() == nil {
				active++
				go func() {
					defer func() { done <- struct{}{} }()
					if err := api.runOneStorageJob(ctx); err != nil && ctx.Err() == nil {
						api.recordSystemLog(ctx, "error", "storage", "execution_failed")
					}
				}()
			}
		}
		select {
		case <-ctx.Done():
			for active > 0 {
				<-done
				active--
			}
			return
		case <-done:
			active--
			select {
			case <-ticker.C:
			case <-ctx.Done():
				for active > 0 {
					<-done
					active--
				}
				return
			}
		case <-ticker.C:
		}
		for {
			select {
			case <-done:
				active--
			default:
				goto next
			}
		}
	next:
	}
}

// Keep a small typed helper for workers that read JSON inside a locked transaction.
func decodeOrganized(data []byte) organizedSettings {
	c := organizedSettings{Concurrency: 4}
	_ = json.Unmarshal(data, &c)
	return c
}
