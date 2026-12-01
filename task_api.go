package main

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) listTasks(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT d.id,d.task_key,d.name,d.category,d.description,d.enabled,d.mode,
		d.interval_seconds,d.cron_expression,d.timezone,d.timeout_seconds,d.max_attempts,
		d.next_run_at,d.revision,
		CASE WHEN active.status IS NOT NULL THEN active.status
			WHEN last_run.status='failed' THEN 'failed' ELSE 'idle' END,
		finished.finished_at,coalesce(finished.result_code,'')
		FROM panelio_media.task_definitions d
		LEFT JOIN LATERAL (SELECT status FROM panelio_media.task_runs
			WHERE server_id=d.server_id AND task_id=d.id AND status IN ('queued','running') LIMIT 1) active ON true
		LEFT JOIN LATERAL (SELECT status,result_code FROM panelio_media.task_runs
			WHERE server_id=d.server_id AND task_id=d.id ORDER BY id DESC LIMIT 1) last_run ON true
		LEFT JOIN LATERAL (SELECT finished_at,result_code FROM panelio_media.task_runs
			WHERE server_id=d.server_id AND task_id=d.id AND finished_at IS NOT NULL ORDER BY id DESC LIMIT 1) finished ON true
		WHERE d.server_id=$1 ORDER BY d.id`, api.serverID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	tasks := make([]taskDefinition, 0)
	for rows.Next() {
		var task taskDefinition
		if err := rows.Scan(&task.ID, &task.Key, &task.Name, &task.Category, &task.Description, &task.Enabled,
			&task.Mode, &task.Interval, &task.Cron, &task.Timezone, &task.Timeout, &task.MaxAttempts,
			&task.Next, &task.Revision, &task.Status, &task.LastFinished, &task.LastCode); err != nil {
			writeError(w, http.StatusInternalServerError, "task_read_failed")
			return
		}
		tasks = append(tasks, task)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (api *mediaAPI) configureTask(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Enabled     *bool  `json:"enabled"`
		Mode        string `json:"mode"`
		Interval    int    `json:"interval_seconds"`
		Cron        string `json:"cron_expression"`
		Timezone    string `json:"timezone"`
		Timeout     int    `json:"timeout_seconds"`
		MaxAttempts int    `json:"max_attempts"`
		Revision    int64  `json:"revision"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Enabled == nil || input.Revision < 1 {
		writeError(w, http.StatusBadRequest, "invalid_task_config")
		return
	}
	task := taskDefinition{Mode: input.Mode, Interval: input.Interval, Cron: input.Cron, Timezone: input.Timezone, Timeout: input.Timeout, MaxAttempts: input.MaxAttempts}
	if _, err := nextTaskTime(task, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_task_config")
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
	var revision int64
	err = tx.QueryRow(ctx, "SELECT revision FROM panelio_media.task_definitions WHERE server_id=$1 AND id=$2 FOR UPDATE", api.serverID, id).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task_not_found")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if revision != input.Revision {
		writeError(w, http.StatusConflict, "task_config_conflict")
		return
	}
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	next, _ := nextTaskTime(task, now)
	var nextValue *time.Time
	if *input.Enabled {
		nextValue = &next
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.task_definitions SET enabled=$3,mode=$4,interval_seconds=$5,
		cron_expression=$6,timezone=$7,timeout_seconds=$8,max_attempts=$9,next_run_at=$10,
		updated_by=$11,updated_at=clock_timestamp(),revision=revision+1 WHERE server_id=$1 AND id=$2`,
		api.serverID, id, *input.Enabled, input.Mode, input.Interval, input.Cron, input.Timezone, input.Timeout, input.MaxAttempts, nextValue, user.ID)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id)
		VALUES($1,$2,'task_configured',$3)`, api.serverID, user.ID, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revision": revision + 1, "next_run_at": nextValue})
}

func (api *mediaAPI) triggerTask(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var exists bool
	if err := api.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM panelio_media.task_definitions WHERE server_id=$1 AND id=$2)", api.serverID, id).Scan(&exists); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "task_not_found")
		return
	}
	var runID int64
	err := api.db.QueryRow(ctx, `WITH run AS (
		INSERT INTO panelio_media.task_runs(server_id,task_id,trigger_type,requested_by)
		VALUES($1,$2,'manual',$3) ON CONFLICT (server_id,task_id) WHERE status IN ('queued','running') DO NOTHING RETURNING id
	), recorded AS(
		INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id)
		SELECT $1,$3,'task_triggered',id FROM run
	) SELECT id FROM run`, api.serverID, id, user.ID).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "task_already_active")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": runID, "status": "queued"})
}

type taskRun struct {
	ID       int64      `json:"id"`
	TaskID   int64      `json:"task_id"`
	TaskName string     `json:"task_name"`
	TaskKey  string     `json:"task_key"`
	Status   string     `json:"status"`
	Trigger  string     `json:"trigger"`
	Attempts int        `json:"attempts"`
	Created  time.Time  `json:"created_at"`
	Started  *time.Time `json:"started_at"`
	Finished *time.Time `json:"finished_at"`
	Code     string     `json:"result_code"`
	Count    *int64     `json:"result_count"`
}

func (api *mediaAPI) listTaskRuns(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var id int64
	if r.PathValue("id") != "" {
		var ok bool
		id, ok = requestID(w, r)
		if !ok {
			return
		}
	}
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	hideRoutine := r.URL.Query().Get("hide_routine")
	if hideRoutine != "" && hideRoutine != "true" && hideRoutine != "false" {
		writeError(w, http.StatusBadRequest, "invalid_task_filter")
		return
	}
	if status != "" && status != "queued" && status != "running" && status != "completed" && status != "failed" {
		writeError(w, http.StatusBadRequest, "invalid_task_status")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var exists bool
	if err := api.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM panelio_media.task_definitions WHERE server_id=$1 AND id=$2)", api.serverID, id).Scan(&exists); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if !exists && id != 0 {
		writeError(w, http.StatusNotFound, "task_not_found")
		return
	}
	rows, err := api.db.Query(ctx, `SELECT r.id,r.task_id,d.name,d.task_key,r.status,r.trigger_type,r.attempts,
		r.created_at,r.started_at,r.finished_at,r.result_code,r.result_count
		FROM panelio_media.task_runs r JOIN panelio_media.task_definitions d ON d.server_id=r.server_id AND d.id=r.task_id
		WHERE r.server_id=$1 AND ($2::bigint=0 OR r.task_id=$2) AND ($5='' OR r.status=$5)
		AND (NOT $6::boolean OR r.status<>'completed' OR d.task_key NOT IN ('infrastructure.health','sessions.cleanup'))
		ORDER BY r.id DESC LIMIT $3 OFFSET $4`, api.serverID, id, limit, offset, status, hideRoutine == "true")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	runs := make([]taskRun, 0)
	for rows.Next() {
		var run taskRun
		if err := rows.Scan(&run.ID, &run.TaskID, &run.TaskName, &run.TaskKey, &run.Status, &run.Trigger, &run.Attempts,
			&run.Created, &run.Started, &run.Finished, &run.Code, &run.Count); err != nil {
			writeError(w, http.StatusInternalServerError, "task_read_failed")
			return
		}
		runs = append(runs, run)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}
