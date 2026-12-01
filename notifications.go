package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) recordAdminNotification(ctx context.Context, severity, component, code string) {
	if api.db == nil || severity == "info" {
		return
	}
	titles := map[string]string{
		"execution_failed":           "计划任务执行失败",
		"request_rejected":           "访问请求被拒绝",
		"webhook_host_rejected":      "Telegram Webhook 域名校验失败",
		"storage_config_load_failed": "存储配置读取失败",
		"media_worker_failed":        "媒体任务执行失败",
	}
	label := titles[code]
	if label == "" {
		label = "系统运行异常"
	}
	fingerprintBytes := sha256.Sum256([]byte(component + "\x00" + code))
	fingerprint := hex.EncodeToString(fingerprintBytes[:])
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, _ = api.db.Exec(bounded, `INSERT INTO panelio_media.admin_notifications
	 (server_id,fingerprint,window_started_at,severity,component,code,title,body)
	 VALUES($1,$2,date_trunc('hour',clock_timestamp()),$3,$4,$5,$6,$7)
	 ON CONFLICT(server_id,fingerprint,window_started_at) DO UPDATE SET
	 severity=CASE WHEN EXCLUDED.severity='error' THEN 'error' ELSE admin_notifications.severity END,
	 occurrences=LEAST(admin_notifications.occurrences+1,10000),updated_at=clock_timestamp()`,
		api.serverID, fingerprint, severity, component, code, label,
		"组件 "+component+" · "+code)
}

func (api *mediaAPI) registerNotificationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/notifications", api.protect(true, api.listAdminNotifications))
	mux.HandleFunc("POST /api/v1/admin/notifications/{id}/read", api.protect(true, api.markAdminNotificationRead))
	mux.HandleFunc("POST /api/v1/admin/notifications/read-all", api.protect(true, api.markAllAdminNotificationsRead))
}

func (api *mediaAPI) listAdminNotifications(w http.ResponseWriter, r *http.Request, user mediaUser) {
	filter := r.URL.Query().Get("filter")
	if filter == "" {
		filter = "all"
	}
	if filter != "all" && filter != "unread" {
		writeError(w, http.StatusBadRequest, "invalid_notification_filter")
		return
	}
	limit, offset := 30, 0
	var err error
	if text := r.URL.Query().Get("limit"); text != "" {
		limit, err = strconv.Atoi(text)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit")
			return
		}
	}
	if text := r.URL.Query().Get("offset"); text != "" {
		offset, err = strconv.Atoi(text)
		if err != nil || offset < 0 || offset > 1000000 {
			writeError(w, http.StatusBadRequest, "invalid_offset")
			return
		}
	}
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil && r.URL.Query().Get("after") != "" || after < 0 {
		writeError(w, http.StatusBadRequest, "invalid_notification_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var unread int64
	if err = api.db.QueryRow(ctx, `SELECT count(*) FROM panelio_media.admin_notifications n
	 WHERE n.server_id=$1 AND NOT EXISTS(SELECT 1 FROM panelio_media.admin_notification_reads r
	 WHERE r.server_id=n.server_id AND r.notification_id=n.id AND r.user_id=$2)`, api.serverID, user.ID).Scan(&unread); catalogError(w, err) {
		return
	}
	query := `SELECT n.id,n.severity,n.component,n.code,n.title,n.body,n.occurrences,n.created_at,n.updated_at,
	 EXISTS(SELECT 1 FROM panelio_media.admin_notification_reads r WHERE r.server_id=n.server_id AND r.notification_id=n.id AND r.user_id=$2) AS read
	 FROM panelio_media.admin_notifications n WHERE n.server_id=$1 AND n.id>$3
	 AND ($4<>'unread' OR NOT EXISTS(SELECT 1 FROM panelio_media.admin_notification_reads r WHERE r.server_id=n.server_id AND r.notification_id=n.id AND r.user_id=$2))
	 ORDER BY n.id DESC LIMIT $5 OFFSET $6`
	rows, err := api.db.Query(ctx, query, api.serverID, user.ID, after, filter, limit, offset)
	if catalogError(w, err) {
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	var newest int64
	if err = api.db.QueryRow(ctx, `SELECT coalesce(max(id),0) FROM panelio_media.admin_notifications WHERE server_id=$1`, api.serverID).Scan(&newest); catalogError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": items, "unread_count": unread, "newest_id": newest, "limit": limit, "offset": offset})
}

func (api *mediaAPI) markAdminNotificationRead(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tag, err := api.db.Exec(ctx, `INSERT INTO panelio_media.admin_notification_reads(server_id,notification_id,user_id)
	 SELECT $1,n.id,$3 FROM panelio_media.admin_notifications n WHERE n.server_id=$1 AND n.id=$2
	 ON CONFLICT(server_id,notification_id,user_id) DO NOTHING`, api.serverID, id, user.ID)
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err = api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.admin_notifications WHERE server_id=$1 AND id=$2)`, api.serverID, id).Scan(&exists); catalogError(w, err) {
			return
		}
		if !exists {
			writeError(w, http.StatusNotFound, "notification_not_found")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *mediaAPI) markAllAdminNotificationsRead(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	_, err := api.db.Exec(ctx, `INSERT INTO panelio_media.admin_notification_reads(server_id,notification_id,user_id)
	 SELECT n.server_id,n.id,$2 FROM panelio_media.admin_notifications n WHERE n.server_id=$1
	 ON CONFLICT(server_id,notification_id,user_id) DO NOTHING`, api.serverID, user.ID)
	if catalogError(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errNotificationNotFound = errors.New("notification not found")
