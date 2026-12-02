package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

type storageJobView struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	FileName     string     `json:"file_name"`
	Size         int64      `json:"size_bytes"`
	Offset       int64      `json:"offset_bytes"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	ResultCode   string     `json:"result_code"`
	ResultFileID string     `json:"result_file_id,omitempty"`
	Created      time.Time  `json:"created_at"`
	Finished     *time.Time `json:"finished_at"`
	Available    time.Time  `json:"available_at"`
	SourcePath   string     `json:"source_relative_path"`
	TargetPath   string     `json:"target_relative_path"`
}

func validTransferPath(value string) bool {
	return value != "" && len(value) <= 2048 && value == path.Clean(value) && !strings.HasPrefix(value, "/") && value != "." && value != ".." && !strings.HasPrefix(value, "../") && !strings.ContainsAny(value, "\\:\x00\r\n") && !strings.ContainsFunc(value, unicode.IsControl)
}
func safeDriveName(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, value)
	value = strings.TrimSpace(value)
	if len(value) > 180 {
		runes := []rune(value)
		for len(string(runes)) > 180 {
			runes = runes[:len(runes)-1]
		}
		value = string(runes)
	}
	if value == "" || value == "." || value == ".." {
		return "drive-file"
	}
	return value
}
func (api *mediaAPI) registerIntegrationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/integrations/telegram/webhook", api.telegramWebhook)
	mux.HandleFunc("GET /api/v1/admin/integrations", api.protect(true, api.integrationStatus))
	mux.HandleFunc("POST /api/v1/admin/integrations/check", api.protect(true, api.checkIntegrations))
	mux.HandleFunc("POST /api/v1/admin/integrations/telegram/webhook/register", api.protect(true, api.registerTelegramWebhook))
	mux.HandleFunc("GET /api/v1/admin/drive/files", api.protect(true, api.listDriveFiles))
	mux.HandleFunc("GET /api/v1/admin/drive/spaces", api.protect(true, api.driveSpaces))
	mux.HandleFunc("GET /api/v1/admin/storage/jobs", api.protect(true, api.listStorageJobs))
	mux.HandleFunc("GET /api/v1/admin/storage/jobs/summary", api.protect(true, api.storageSummary))
	mux.HandleFunc("POST /api/v1/admin/storage/jobs", api.protect(true, api.createStorageJob))
	mux.HandleFunc("POST /api/v1/admin/storage/jobs/{id}/control", api.protect(true, api.controlStorageJob))
	api.registerStorageAccessRoutes(mux)
	mux.HandleFunc("GET /api/v1/admin/storage/upload", api.protect(true, api.organizedStatus))
	mux.HandleFunc("POST /api/v1/admin/storage/upload/scan", api.protect(true, api.scanOrganizedAPI))
}
func (api *mediaAPI) checkIntegrations(w http.ResponseWriter, r *http.Request, user mediaUser) {
	runtime := api.integrationSnapshot()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	type result struct {
		Configured        bool   `json:"configured"`
		Connected         bool   `json:"connected"`
		Count             int    `json:"count,omitempty"`
		BotName           string `json:"bot_name,omitempty"`
		WebhookRegistered bool   `json:"webhook_registered"`
		PendingUpdates    int    `json:"pending_updates,omitempty"`
		Error             string `json:"error,omitempty"`
	}
	checks := map[string]result{}
	if runtime.drive == nil || !runtime.drive.enabled() || runtime.transferRoot == nil {
		checks["google_drive"] = result{Error: "not_configured"}
	} else {
		files, _, err := runtime.drive.listFiles(ctx, "", "")
		check := result{Configured: true}
		if err != nil {
			check.Error = integrationCheckCode(err)
		} else {
			check.Connected = true
			check.Count = len(files)
		}
		checks["google_drive"] = check
	}
	if runtime.qb == nil || !runtime.qb.enabled() || runtime.qbRoot == nil {
		checks["qbittorrent"] = result{Error: "not_configured"}
	} else {
		torrents, err := runtime.qb.completed(ctx)
		check := result{Configured: true}
		if err != nil {
			check.Error = integrationCheckCode(err)
		} else {
			check.Connected = true
			check.Count = len(torrents)
		}
		checks["qbittorrent"] = check
	}
	if runtime.telegram == nil || !runtime.telegram.enabled() {
		checks["telegram"] = result{Error: "not_configured"}
	} else {
		botName, err := runtime.telegram.check(ctx)
		check := result{Configured: true}
		if err != nil {
			check.Error = integrationCheckCode(err)
		} else {
			info, infoErr := runtime.telegram.webhookInfo(ctx)
			if infoErr != nil {
				check.Error = integrationCheckCode(infoErr)
			} else {
				check.Connected = true
				check.BotName = botName
				check.Count = len(runtime.telegram.chats)
				check.PendingUpdates = info.Pending
				expected := strings.TrimRight(api.publicAddress(r.Context()), "/") + "/api/v1/integrations/telegram/webhook"
				check.WebhookRegistered = api.publicAddress(r.Context()) != "" && info.URL == expected
			}
		}
		checks["telegram"] = check
	}
	writeJSON(w, 200, map[string]any{"integrations": checks, "checked_at": time.Now().UTC()})
}
func integrationCheckCode(err error) string {
	var provider *providerError
	if errors.As(err, &provider) {
		switch provider.Code {
		case "google_oauth_token_rejected":
			return "oauth_token_rejected"
		case "google_oauth_client_rejected":
			return "oauth_client_rejected"
		case "google_oauth_authorization_rejected":
			return "authorization_failed"
		}
	}
	switch {
	case strings.Contains(err.Error(), "quota"):
		return "quota_limited"
	case strings.Contains(err.Error(), "authorization") || strings.Contains(err.Error(), "login failed"):
		return "authorization_failed"
	case strings.Contains(err.Error(), "not found"):
		return "not_found"
	default:
		return "connection_failed"
	}
}
func (api *mediaAPI) integrationStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	runtime := api.integrationSnapshot()
	writeJSON(w, 200, map[string]any{
		"google_drive_configured":        runtime.drive != nil && runtime.drive.enabled() && runtime.transferRoot != nil,
		"google_drive_folder_configured": runtime.drive != nil && runtime.drive.folderID != "",
		"qbittorrent_configured":         runtime.qb != nil && runtime.qb.enabled() && runtime.qbRoot != nil,
		"telegram_configured":            runtime.telegram != nil && runtime.telegram.enabled(),
		"telegram_chat_count":            len(runtime.config.telegramChats),
		"telegram_webhook_path":          "/api/v1/integrations/telegram/webhook",
		"telegram_webhook_url":           strings.TrimRight(api.publicAddress(r.Context()), "/") + "/api/v1/integrations/telegram/webhook",
		"telegram_webhook_ready":         runtime.telegram != nil && runtime.telegram.enabled() && api.publicAddress(r.Context()) != "",
	})
}
func (api *mediaAPI) registerTelegramWebhook(w http.ResponseWriter, r *http.Request, user mediaUser) {
	telegram := api.integrationSnapshot().telegram
	if telegram == nil || !telegram.enabled() {
		writeError(w, 409, "telegram_not_configured")
		return
	}
	if api.publicAddress(r.Context()) == "" {
		writeError(w, 409, "telegram_public_url_required")
		return
	}
	webhookURL := strings.TrimRight(api.publicAddress(r.Context()), "/") + "/api/v1/integrations/telegram/webhook"
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := telegram.setWebhook(ctx, webhookURL); err != nil {
		var provider *providerError
		if errors.As(err, &provider) && provider.Code == "telegram_rate_limited" {
			writeError(w, 429, provider.Code)
			return
		}
		writeError(w, 502, "telegram_webhook_registration_failed")
		return
	}
	auditRecorded := true
	if _, err := api.db.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,'telegram_webhook_registered',$3)`, api.serverID, user.ID, api.serverID); err != nil {
		auditRecorded = false
		log.Printf("telegram webhook registration audit write failed")
	}
	writeJSON(w, 200, map[string]any{"registered": true, "audit_recorded": auditRecorded, "webhook_url": webhookURL})
}
func (api *mediaAPI) storageSummary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	row, err := api.db.Query(ctx, `SELECT
		count(*) FILTER(WHERE status='queued') AS queued,count(*) FILTER(WHERE status='running') AS running,
		count(*) FILTER(WHERE status='paused') AS paused,count(*) FILTER(WHERE status='failed') AS failed,
		count(*) FILTER(WHERE status='completed' AND finished_at>=clock_timestamp()-interval '24 hours') AS completed_24h,
		coalesce(sum(size_bytes) FILTER(WHERE status='completed' AND finished_at>=clock_timestamp()-interval '24 hours'),0) AS bytes_24h,
		count(*) FILTER(WHERE kind='qb_upload' AND status IN ('queued','running')) AS qb_pending
		FROM panelio_media.storage_jobs WHERE server_id=$1`, api.serverID)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	summary, err := pgx.CollectOneRow(row, pgx.RowToMap)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	upload, _, err := api.organizedConfig(ctx)
	if catalogError(w, err) {
		return
	}
	summary["upload_concurrency"] = upload.Concurrency
	writeJSON(w, 200, summary)
}
func (api *mediaAPI) listDriveFiles(w http.ResponseWriter, r *http.Request, user mediaUser) {
	drive := api.integrationSnapshot().drive
	if drive == nil || !drive.enabled() {
		writeError(w, 409, "google_drive_not_configured")
		return
	}
	query := r.URL.Query().Get("q")
	pageToken := r.URL.Query().Get("page_token")
	folderID := r.URL.Query().Get("folder_id")
	if len(query) > 200 || len(pageToken) > 2048 || strings.ContainsAny(pageToken, "\r\n") || (folderID != "" && !googleFileIDPattern.MatchString(folderID)) {
		writeError(w, 400, "invalid_drive_query")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	root, err := drive.folderInfo(ctx, drive.folderID)
	if err != nil {
		integrationError(w, err)
		return
	}
	folder := root
	if folderID != "" && folderID != root.ID {
		folder, err = drive.folderInfo(ctx, folderID)
		if err != nil {
			integrationError(w, err)
			return
		}
	}
	files, next, err := drive.listFilesInSpace(ctx, folder.ID, folder.DriveID, query, pageToken)
	if err != nil {
		integrationError(w, err)
		return
	}
	breadcrumbs := drive.browserBreadcrumbs(ctx, folder, root)
	writeJSON(w, 200, map[string]any{"files": files, "next_page_token": next, "folder": folder, "root": root, "breadcrumbs": breadcrumbs, "space_kind": driveSpaceKind(folder)})
}
func integrationError(w http.ResponseWriter, err error) {
	var provider *providerError
	if errors.As(err, &provider) {
		if provider.Code == "telegram_rate_limited" {
			writeError(w, 429, provider.Code)
			return
		}
	}
	code := "integration_request_failed"
	message := err.Error()
	switch {
	case strings.Contains(message, "not configured"):
		code = "integration_not_configured"
	case strings.Contains(message, "Google Docs editor files"):
		code = "drive_media_file_unsupported"
	case strings.Contains(message, "not found"):
		code = "integration_file_not_found"
	case strings.Contains(message, "quota limit"):
		code = "integration_quota_limited"
	case strings.Contains(message, "authorization"):
		code = "integration_authorization_failed"
	case strings.Contains(message, "invalid"):
		code = "integration_invalid_response"
	}
	writeError(w, 502, code)
}
func (api *mediaAPI) createStorageJob(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Kind       string `json:"kind"`
		FileID     string `json:"file_id"`
		TargetPath string `json:"target_path"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Kind != "drive_download" || !googleFileIDPattern.MatchString(input.FileID) {
		writeError(w, 400, "invalid_storage_job")
		return
	}
	runtime := api.integrationSnapshot()
	if runtime.drive == nil || !runtime.drive.enabled() || runtime.transferRoot == nil || len(runtime.transferKey) != 32 {
		writeError(w, 409, "google_drive_not_configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	file, err := runtime.drive.getFile(ctx, input.FileID)
	if err != nil {
		integrationError(w, err)
		return
	}
	if input.TargetPath == "" {
		input.TargetPath = safeDriveName(file.Name)
	}
	if !validTransferPath(input.TargetPath) {
		writeError(w, 400, "invalid_transfer_path")
		return
	}
	ctx, cancel = databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var revision int64
	if err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR SHARE`, api.serverID).Scan(&revision); err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	if revision != runtime.revision {
		writeError(w, 409, "storage_config_conflict")
		return
	}
	var id int64
	key := randomID()
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.storage_jobs(server_id,kind,source_key,google_file_id,destination_relative_path,file_name,google_parent_id,size_bytes,source_modified_ns,md5_checksum,requested_by)
		VALUES($1,'drive_download',$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, api.serverID, key, file.ID, input.TargetPath, file.Name, runtime.drive.folderID, file.Size, driveModifiedNS(file), file.MD5, user.ID).Scan(&id)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,'storage_job_created',$3)`, api.serverID, user.ID, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "kind": "drive_download", "status": "queued", "file_name": file.Name, "size_bytes": file.Size})
}
func (api *mediaAPI) listStorageJobs(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	kind, status := r.URL.Query().Get("kind"), r.URL.Query().Get("status")
	if kind != "" && kind != "drive_download" && kind != "qb_upload" && kind != "organized_upload" {
		writeError(w, 400, "invalid_storage_filter")
		return
	}
	if status != "" && !map[string]bool{"queued": true, "running": true, "paused": true, "completed": true, "failed": true, "cancelled": true}[status] {
		writeError(w, 400, "invalid_storage_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT id,kind,file_name,size_bytes,offset_bytes,status,attempts,result_code,result_file_id,created_at,finished_at,available_at,source_relative_path,COALESCE(NULLIF(target_relative_path,''),destination_relative_path)
		FROM panelio_media.storage_jobs WHERE server_id=$1 AND ($2='' OR kind=$2) AND ($3='' OR status=$3)
		ORDER BY id DESC LIMIT $4 OFFSET $5`, api.serverID, kind, status, limit, offset)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	defer rows.Close()
	jobs := make([]storageJobView, 0)
	for rows.Next() {
		var job storageJobView
		if err = rows.Scan(&job.ID, &job.Kind, &job.FileName, &job.Size, &job.Offset, &job.Status, &job.Attempts, &job.ResultCode, &job.ResultFileID, &job.Created, &job.Finished, &job.Available, &job.SourcePath, &job.TargetPath); err != nil {
			writeError(w, 500, "storage_job_read_failed")
			return
		}
		jobs = append(jobs, job)
	}
	if rows.Err() != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"jobs": jobs, "limit": limit, "offset": offset})
}
func (api *mediaAPI) controlStorageJob(w http.ResponseWriter, r *http.Request, user mediaUser) {
	runtime := api.integrationSnapshot()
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
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	defer tx.Rollback(ctx)
	cleanupCancelledPartial := false
	var cancelTarget string
	switch input.Action {
	case "pause":
		err = tx.QueryRow(ctx, `UPDATE panelio_media.storage_jobs SET status='paused',owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND status IN ('queued','running') RETURNING id`, api.serverID, id).Scan(&id)
	case "resume":
		err = tx.QueryRow(ctx, `UPDATE panelio_media.storage_jobs SET status='queued',attempts=0,available_at=clock_timestamp(),finished_at=NULL,result_code='' WHERE server_id=$1 AND id=$2 AND status='paused' RETURNING id`, api.serverID, id).Scan(&id)
	case "retry":
		var kind, fileID, sourcePath, targetPath, oldMD5, fileName string
		var size, sourceModifiedNS int64
		err = tx.QueryRow(ctx, `SELECT kind,google_file_id,source_relative_path,destination_relative_path,file_name,size_bytes,source_modified_ns,md5_checksum
			FROM panelio_media.storage_jobs WHERE server_id=$1 AND id=$2 AND status='failed' FOR UPDATE`, api.serverID, id).
			Scan(&kind, &fileID, &sourcePath, &targetPath, &fileName, &size, &sourceModifiedNS, &oldMD5)
		if err == nil {
			resetSnapshot := false
			newSize, newModifiedNS, newMD5, newName := size, sourceModifiedNS, oldMD5, fileName
			switch kind {
			case "drive_download":
				if runtime.drive == nil || !runtime.drive.enabled() {
					writeError(w, 409, "google_drive_not_configured")
					return
				}
				remote, refreshErr := runtime.drive.getFile(ctx, fileID)
				if refreshErr != nil {
					integrationError(w, refreshErr)
					return
				}
				newModifiedNS = driveModifiedNS(remote)
				newSize, newMD5, newName = remote.Size, remote.MD5, remote.Name
				resetSnapshot = newSize != size || !strings.EqualFold(newMD5, oldMD5) || sourceModifiedNS != 0 && newModifiedNS != sourceModifiedNS
			case "qb_upload", "organized_upload":
				sourceRoot := runtime.qbRoot
				if kind == "organized_upload" {
					sourceRoot = api.organizedRoot
				}
				if sourceRoot == nil {
					writeError(w, 409, "qbittorrent_not_configured")
					return
				}
				info, statErr := sourceRoot.Stat(sourcePath)
				if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<50 {
					writeError(w, 409, "qb_source_unavailable")
					return
				}
				newSize, newModifiedNS, newName = info.Size(), info.ModTime().UnixNano(), path.Base(sourcePath)
				if kind == "organized_upload" && (newSize != size || newModifiedNS != sourceModifiedNS) {
					writeError(w, 409, "organized_source_changed")
					return
				}
				// Size and modification time alone cannot prove the source contents are unchanged.
				resetSnapshot, newMD5 = true, ""
				if kind == "organized_upload" {
					resetSnapshot, newMD5 = false, oldMD5
				}
			default:
				writeError(w, 409, "storage_job_state_conflict")
				return
			}
			err = tx.QueryRow(ctx, `UPDATE panelio_media.storage_jobs SET status='queued',attempts=0,available_at=clock_timestamp(),finished_at=NULL,result_code='',file_name=$7,
			size_bytes=CASE WHEN $3 THEN $4 ELSE size_bytes END,source_modified_ns=CASE WHEN $3 THEN $5 ELSE source_modified_ns END,
			md5_checksum=CASE WHEN $3 THEN $6 ELSE md5_checksum END,offset_bytes=CASE WHEN $3 THEN 0 ELSE offset_bytes END,
			upload_session=CASE WHEN $3 THEN NULL ELSE upload_session END,result_file_id=CASE WHEN $3 THEN '' ELSE result_file_id END
			WHERE server_id=$1 AND id=$2 AND status='failed' RETURNING id`, api.serverID, id, resetSnapshot, newSize, newModifiedNS, newMD5, newName).Scan(&id)
		}
	case "cancel":
		var previousStatus, kind string
		err = tx.QueryRow(ctx, `SELECT status,kind,destination_relative_path FROM panelio_media.storage_jobs WHERE server_id=$1 AND id=$2 AND status IN ('queued','running','paused','failed') FOR UPDATE`, api.serverID, id).Scan(&previousStatus, &kind, &cancelTarget)
		if err == nil {
			err = tx.QueryRow(ctx, `UPDATE panelio_media.storage_jobs SET status='cancelled',owner_token=NULL,lease_until=NULL,finished_at=clock_timestamp() WHERE server_id=$1 AND id=$2 AND status IN ('queued','running','paused','failed') RETURNING id`, api.serverID, id).Scan(&id)
			cleanupCancelledPartial = err == nil && kind == "drive_download" && previousStatus != "running"
		}
	default:
		writeError(w, 400, "invalid_job_action")
		return
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "storage_job_controlled")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "storage_job_state_conflict")
		return
	}
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	if cleanupCancelledPartial {
		api.cleanupCancelledDownload(id, cancelTarget)
	}
	w.WriteHeader(204)
}
