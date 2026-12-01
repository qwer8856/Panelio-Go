package main

import (
	"net/http"
	"time"
)

var auditActions = map[string]bool{
	"account_created": true, "account_configured": true, "entry_created": true, "entry_configured": true, "entry_deleted": true, "entry_config_viewed": true,
	"account_enabled": true, "account_disabled": true, "scan_requested": true,
	"task_configured": true, "task_triggered": true,
	"library_created": true, "library_configured": true, "source_created": true, "source_configured": true,
	"catalog_job_requested": true, "catalog_job_controlled": true, "metadata_match_requested": true,
	"strm_export_created": true, "strm_export_revoked": true,
	"storage_job_created": true, "storage_job_controlled": true,
	"integration_configured":      true,
	"telegram_webhook_registered": true,
	"module_configured":           true, "subtitle_created": true, "subtitle_deleted": true,
}

func (api *mediaAPI) listAuditEvents(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	action := r.URL.Query().Get("action")
	if action != "" && !auditActions[action] {
		writeError(w, http.StatusBadRequest, "invalid_audit_action")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT e.id,u.username,e.action,e.target_id,e.created_at
		FROM panelio_media.audit_events e JOIN panelio_media.users u
		ON u.server_id=e.server_id AND u.id=e.actor_id
		WHERE e.server_id=$1 AND ($2='' OR e.action=$2)
		ORDER BY e.id DESC LIMIT $3 OFFSET $4`, api.serverID, action, limit, offset)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	type event struct {
		ID       int64     `json:"id"`
		Actor    string    `json:"actor"`
		Action   string    `json:"action"`
		TargetID int64     `json:"target_id"`
		Created  time.Time `json:"created_at"`
	}
	events := make([]event, 0)
	for rows.Next() {
		var item event
		if err := rows.Scan(&item.ID, &item.Actor, &item.Action, &item.TargetID, &item.Created); err != nil {
			writeError(w, http.StatusInternalServerError, "audit_read_failed")
			return
		}
		events = append(events, item)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "limit": limit, "offset": offset})
}
