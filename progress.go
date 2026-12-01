package main

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

type watchProgress struct {
	PositionMS int64      `json:"position_ms"`
	Finished   bool       `json:"finished"`
	Revision   int64      `json:"revision"`
	UpdatedAt  *time.Time `json:"updated_at"`
}

func (api *mediaAPI) getProgress(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if _, _, err := api.findItem(ctx, id); itemError(w, err) {
		return
	}
	var progress watchProgress
	err := api.db.QueryRow(ctx, `SELECT position_ms, finished, revision, updated_at
		FROM panelio_media.progress WHERE server_id = $1 AND user_id = $2 AND item_id = $3`,
		api.serverID, user.ID, id).Scan(&progress.PositionMS, &progress.Finished, &progress.Revision, &progress.UpdatedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, progress)
}

func (api *mediaAPI) saveProgress(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var update struct {
		PositionMS *int64 `json:"position_ms"`
		Finished   *bool  `json:"finished"`
		Revision   *int64 `json:"revision"`
	}
	if !decodeJSON(w, r, &update) {
		return
	}
	if update.PositionMS == nil || *update.PositionMS < 0 || *update.PositionMS > 365*24*60*60*1000 ||
		update.Finished == nil || update.Revision == nil || *update.Revision < 0 || *update.Revision >= 1<<62 {
		writeError(w, http.StatusBadRequest, "invalid_progress")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if _, _, err := api.findItem(ctx, id); itemError(w, err) {
		return
	}
	var progress watchProgress
	// New progress must start at revision zero. Existing progress advances by
	// compare-and-swap, so delayed or concurrent updates receive a conflict.
	err := api.db.QueryRow(ctx, `
		INSERT INTO panelio_media.progress AS p
			(server_id, user_id, item_id, position_ms, finished, revision)
		SELECT $1, $2, $3, $4, $5, 1 WHERE $6::bigint = 0
		ON CONFLICT (server_id, user_id, item_id) DO NOTHING
		RETURNING position_ms, finished, revision, updated_at`,
		api.serverID, user.ID, id, *update.PositionMS, *update.Finished, *update.Revision).
		Scan(&progress.PositionMS, &progress.Finished, &progress.Revision, &progress.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) && *update.Revision > 0 {
		err = api.db.QueryRow(ctx, `UPDATE panelio_media.progress SET
			position_ms = $4, finished = $5, revision = revision + 1, updated_at = clock_timestamp()
			WHERE server_id = $1 AND user_id = $2 AND item_id = $3 AND revision = $6
			RETURNING position_ms, finished, revision, updated_at`,
			api.serverID, user.ID, id, *update.PositionMS, *update.Finished, *update.Revision).
			Scan(&progress.PositionMS, &progress.Finished, &progress.Revision, &progress.UpdatedAt)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "progress_conflict")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, progress)
}
