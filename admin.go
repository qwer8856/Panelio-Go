package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) adminStats(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var items, bytes, users, active, pending, failed int64
	err := api.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM panelio_media.items WHERE server_id = $1 AND available),
		(SELECT coalesce(sum(size_bytes), 0) FROM panelio_media.items WHERE server_id = $1 AND available),
		(SELECT count(*) FROM panelio_media.users WHERE server_id = $1),
		(SELECT count(*) FROM panelio_media.users WHERE server_id = $1 AND NOT disabled
			AND (valid_until IS NULL OR valid_until > clock_timestamp())),
		(SELECT count(*) FROM panelio_media.scan_jobs WHERE server_id = $1 AND status = 'pending'),
		(SELECT count(*) FROM panelio_media.scan_jobs WHERE server_id = $1 AND status = 'failed')`,
		api.serverID).Scan(&items, &bytes, &users, &active, &pending, &failed)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server_id": api.serverID, "item_count": items, "size_bytes": bytes,
		"user_count": users, "active_users": active, "pending_scans": pending,
		"failed_scans": failed, "updated_at": time.Now().UTC(),
	})
}

func (api *mediaAPI) adminUsers(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.listManagedUsers(w, r, user)
}

func (api *mediaAPI) updateUser(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var update struct {
		Disabled *bool `json:"disabled"`
	}
	if !decodeJSON(w, r, &update) {
		return
	}
	if update.Disabled == nil {
		writeError(w, http.StatusBadRequest, "disabled_required")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var admin, disabled bool
	err = tx.QueryRow(ctx, `SELECT is_admin, disabled FROM panelio_media.users
		WHERE server_id = $1 AND id = $2 FOR UPDATE`, api.serverID, id).Scan(&admin, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "user_not_found")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if admin {
		writeError(w, http.StatusForbidden, "admin_account_protected")
		return
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.users SET disabled = $3,revision=revision+1,updated_at=clock_timestamp()
		WHERE server_id = $1 AND id = $2`, api.serverID, id, *update.Disabled)
	if err == nil && *update.Disabled {
		_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sessions
			WHERE server_id = $1 AND user_id = $2`, api.serverID, id)
	}
	if err == nil && disabled != *update.Disabled {
		action := "account_enabled"
		if *update.Disabled {
			action = "account_disabled"
		}
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.audit_events (server_id, actor_id, action, target_id)
			VALUES ($1, $2, $3, $4)`, api.serverID, user.ID, action, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type scanJob struct {
	ID         int64      `json:"id"`
	ServerID   int64      `json:"server_id"`
	Status     string     `json:"status"`
	ItemCount  *int       `json:"item_count"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (api *mediaAPI) listScans(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT id, server_id, status, item_count, created_at, finished_at
		FROM panelio_media.scan_jobs WHERE server_id = $1 ORDER BY id DESC LIMIT 30`, api.serverID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	jobs := make([]scanJob, 0)
	for rows.Next() {
		var item scanJob
		if err := rows.Scan(&item.ID, &item.ServerID, &item.Status, &item.ItemCount,
			&item.CreatedAt, &item.FinishedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "job_read_failed")
			return
		}
		jobs = append(jobs, item)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (api *mediaAPI) enqueueScan(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var id int64
	err := api.db.QueryRow(ctx, `WITH job AS (
		INSERT INTO panelio_media.scan_jobs (server_id, requested_by)
		VALUES ($1, $2) ON CONFLICT (server_id) WHERE status = 'pending' DO NOTHING
		RETURNING id
	), recorded AS (
		INSERT INTO panelio_media.audit_events (server_id, actor_id, action, target_id)
		SELECT $1, $2, 'scan_requested', id FROM job
	) SELECT id FROM job`, api.serverID, user.ID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "scan_already_pending")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": "pending", "server_id": api.serverID})
}

func (api *mediaAPI) runScanWorker(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if err := api.runOneScan(ctx); err != nil && ctx.Err() == nil {
			log.Printf("media scan worker could not process server_id=%d", api.serverID)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (api *mediaAPI) runOneScan(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	var id int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.scan_jobs
		WHERE server_id = $1 AND status = 'pending' ORDER BY id
		LIMIT 1 FOR UPDATE SKIP LOCKED`, api.serverID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Keep the job locked while a savepoint contains the catalog replacement.
	// A crash rolls back the replacement and leaves the job available to retry.
	scanTx, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	count, scanErr := scanInTransaction(ctx, scanTx, api.root, api.serverID, api.integrationSnapshot().drive)
	status := "completed"
	if scanErr != nil {
		_ = scanTx.Rollback(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status = "failed"
	} else if err := scanTx.Commit(ctx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE panelio_media.scan_jobs SET
		status = $2, item_count = $3, finished_at = clock_timestamp()
		WHERE id = $1 AND server_id = $4`,
		id, status, count, api.serverID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
