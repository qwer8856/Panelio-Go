package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"
)

type taskDefinition struct {
	ID           int64      `json:"id"`
	Key          string     `json:"key"`
	Name         string     `json:"name"`
	Category     string     `json:"category"`
	Description  string     `json:"description"`
	Enabled      bool       `json:"enabled"`
	Mode         string     `json:"mode"`
	Interval     int        `json:"interval_seconds"`
	Cron         string     `json:"cron_expression"`
	Timezone     string     `json:"timezone"`
	Timeout      int        `json:"timeout_seconds"`
	MaxAttempts  int        `json:"max_attempts"`
	Next         *time.Time `json:"next_run_at"`
	Revision     int64      `json:"revision"`
	Status       string     `json:"status"`
	LastFinished *time.Time `json:"last_finished_at"`
	LastCode     string     `json:"last_result_code"`
}

func seedTasks(ctx context.Context, tx pgx.Tx, serverID int64) error {
	seeds := []struct {
		key, name, category, description string
		interval, timeout                int
		enabled                          bool
	}{
		{"infrastructure.health", "基础设施心跳巡检", "基础设施", "检查数据库与共享服务是否可用。", 15, 10, true},
		{"library.scan", "媒体库全量扫描", "媒体库", "扫描本地目录，原子更新可用文件并保留已有文件 ID。", 300, 1800, false},
		{"library.incremental", "媒体库增量扫描", "媒体库", "遍历已启用的本地来源，只更新新增、变化和消失的文件。", 300, 1800, false},
		{"sessions.cleanup", "过期会话清理", "账号", "清理已过期一天的登录会话，不延长或撤销仍有效的会话。", 3600, 60, true},
		{"storage.qb", "qB 完成文件同步", "存储", "读取已完成下载，去重加入 Google Drive 上传队列。未配置连接时跳过。", 30, 60, true},
		{"logs.cleanup", "系统日志留存清理", "系统", "按数据库中的留存天数清理运行日志，保留安全审计。", 3600, 60, true},
	}
	for _, seed := range seeds {
		if _, err := tx.Exec(ctx, `INSERT INTO panelio_media.task_definitions
			(server_id,task_key,name,category,description,interval_seconds,timeout_seconds,enabled,next_run_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,CASE WHEN $8 THEN clock_timestamp() ELSE NULL END)
			ON CONFLICT (server_id,task_key) DO NOTHING`,
			serverID, seed.key, seed.name, seed.category, seed.description, seed.interval, seed.timeout, seed.enabled); err != nil {
			return err
		}
	}
	return nil
}

func nextTaskTime(task taskDefinition, now time.Time) (time.Time, error) {
	if task.Interval < 5 || task.Interval > 2678400 || task.Timeout < 5 || task.Timeout > 3600 ||
		task.MaxAttempts < 1 || task.MaxAttempts > 4 {
		return time.Time{}, errors.New("invalid task bounds")
	}
	location, err := time.LoadLocation(task.Timezone)
	if err != nil {
		return time.Time{}, errors.New("invalid timezone")
	}
	switch task.Mode {
	case "interval":
		return now.Add(time.Duration(task.Interval) * time.Second), nil
	case "cron":
		if len(task.Cron) > 200 || len(strings.Fields(task.Cron)) != 5 {
			return time.Time{}, errors.New("five-field cron required")
		}
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		schedule, err := parser.Parse(task.Cron)
		if err != nil {
			return time.Time{}, errors.New("invalid cron")
		}
		next := schedule.Next(now.In(location))
		if next.IsZero() {
			return time.Time{}, errors.New("cron has no future occurrence")
		}
		return next.UTC(), nil
	default:
		return time.Time{}, errors.New("invalid schedule mode")
	}
}

func (api *mediaAPI) runBackgroundServices(ctx context.Context) {
	workers := []func(context.Context){
		func(ctx context.Context) {
			api.repeatBackground(ctx, 5*time.Second, "virtual library refresh", api.runVirtualLibraries)
		},
		func(ctx context.Context) {
			api.repeatBackground(ctx, 10*time.Second, "library cover rotation", api.runCoverRotations)
		},
		func(ctx context.Context) { api.repeatBackground(ctx, time.Second, "media probes", api.runMediaProbe) },
		func(ctx context.Context) {
			api.repeatBackground(ctx, time.Minute, "playback cache cleanup", api.cleanupPlaybackCaches)
		},
		func(ctx context.Context) {
			api.repeatBackground(ctx, 5*time.Second, "configuration refresh", api.refreshIntegrationConfig)
		},
		api.runScanWorker,
		func(ctx context.Context) {
			api.repeatBackground(ctx, time.Second, "catalog execution", api.runOneCatalogJob)
		},
		api.runStoragePool,
		func(ctx context.Context) {
			api.repeatBackground(ctx, 30*time.Second, "organized uploads", api.pollOrganized)
		},
		func(ctx context.Context) {
			api.repeatBackground(ctx, time.Second, "telegram notifications", api.runOneTelegramOutbox)
		},
		func(ctx context.Context) {
			api.repeatBackground(ctx, time.Second, "catalog execution", api.runOneCatalogJob)
		},
		func(ctx context.Context) {
			api.repeatBackground(ctx, 10*time.Second, "node heartbeat", api.heartbeatNode)
		},
		func(ctx context.Context) { api.repeatBackground(ctx, time.Second, "task dispatch", api.dispatchTasks) },
		func(ctx context.Context) { api.repeatBackground(ctx, time.Second, "task execution", api.runOneTask) },
		func(ctx context.Context) { api.repeatBackground(ctx, time.Second, "task execution", api.runOneTask) },
	}
	for i := 0; i < 3; i++ {
		workers = append(workers, func(ctx context.Context) { api.repeatBackground(ctx, time.Second, "media probes", api.runMediaProbe) })
	}
	if api.googleNetwork != nil && api.googleNetwork.enabled {
		workers = append(workers, func(ctx context.Context) {
			api.repeatBackground(ctx, googleProbeInterval, "Google network refresh", api.googleNetwork.refreshKnown)
		})
	}
	var pending sync.WaitGroup
	for _, worker := range workers {
		pending.Add(1)
		go func(worker func(context.Context)) {
			defer pending.Done()
			worker(ctx)
		}(worker)
	}
	pending.Wait()
}

func (api *mediaAPI) repeatBackground(ctx context.Context, interval time.Duration, name string, operation func(context.Context) error) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := operation(ctx); err != nil && ctx.Err() == nil {
			log.Printf("%s failed server_id=%d", name, api.serverID)
			api.recordSystemLog(ctx, "error", strings.ReplaceAll(name, " ", "_"), "execution_failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (api *mediaAPI) heartbeatNode(parent context.Context) error {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	preferences := nodePreferences{Name: api.nodeName}
	if _, err := api.readModule(ctx, "nodes", &preferences); err != nil {
		return err
	}
	_, err := api.db.Exec(ctx, `INSERT INTO panelio_media.nodes
		(server_id,node_key,name,line_key,started_at,last_seen_at)
		VALUES ($1,$2,$5,$3,$4,clock_timestamp())
		ON CONFLICT (server_id,node_key) DO UPDATE SET last_seen_at=clock_timestamp(),line_key=EXCLUDED.line_key,name=EXCLUDED.name`,
		api.serverID, api.nodeKey, api.lineKey, api.startedAt, preferences.Name)
	return err
}

func (api *mediaAPI) dispatchTasks(parent context.Context) error {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT id,mode,interval_seconds,cron_expression,timezone,timeout_seconds,max_attempts
		FROM panelio_media.task_definitions WHERE server_id=$1 AND enabled AND next_run_at<=clock_timestamp()
		ORDER BY next_run_at LIMIT 10 FOR UPDATE SKIP LOCKED`, api.serverID)
	if err != nil {
		return err
	}
	tasks := make([]taskDefinition, 0)
	for rows.Next() {
		var task taskDefinition
		if err := rows.Scan(&task.ID, &task.Mode, &task.Interval, &task.Cron, &task.Timezone, &task.Timeout, &task.MaxAttempts); err != nil {
			rows.Close()
			return err
		}
		tasks = append(tasks, task)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
		return err
	}
	for _, task := range tasks {
		next, err := nextTaskTime(task, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO panelio_media.task_runs(server_id,task_id,trigger_type)
			VALUES ($1,$2,'scheduled') ON CONFLICT (server_id,task_id)
			WHERE status IN ('queued','running') DO NOTHING`, api.serverID, task.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE panelio_media.task_definitions SET next_run_at=$3
			WHERE server_id=$1 AND id=$2`, api.serverID, task.ID, next); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type claimedTask struct {
	ID, TaskID                     int64
	Key, Owner                     string
	Timeout, Attempts, MaxAttempts int
}

func (api *mediaAPI) claimTask(parent context.Context) (*claimedTask, error) {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var run claimedTask
	err = tx.QueryRow(ctx, `SELECT r.id,r.task_id,d.task_key,d.timeout_seconds,d.max_attempts,r.attempts
		FROM panelio_media.task_runs r JOIN panelio_media.task_definitions d
		ON d.server_id=r.server_id AND d.id=r.task_id
		WHERE r.server_id=$1 AND ((r.status='queued' AND r.available_at<=clock_timestamp())
			OR (r.status='running' AND r.lease_until<=clock_timestamp()))
		ORDER BY r.created_at LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, api.serverID).
		Scan(&run.ID, &run.TaskID, &run.Key, &run.Timeout, &run.MaxAttempts, &run.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if run.Attempts >= run.MaxAttempts {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.task_runs SET status='failed',result_code='worker_interrupted',
			finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL
			WHERE server_id=$1 AND id=$2`, api.serverID, run.ID)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	run.Owner = randomID()
	run.Attempts++
	_, err = tx.Exec(ctx, `UPDATE panelio_media.task_runs SET status='running',attempts=$4,
		owner_token=$3,lease_until=clock_timestamp()+interval '30 seconds',started_at=clock_timestamp(),node_key=$5
		WHERE server_id=$1 AND id=$2`, api.serverID, run.ID, run.Owner, run.Attempts, api.nodeKey)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &run, nil
}

func (api *mediaAPI) renewTaskLease(ctx context.Context, run *claimedTask) error {
	result, err := api.db.Exec(ctx, `UPDATE panelio_media.task_runs
		SET lease_until=clock_timestamp()+interval '30 seconds'
		WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running'
		AND lease_until>clock_timestamp()`, api.serverID, run.ID, run.Owner)
	if err == nil && result.RowsAffected() != 1 {
		return errors.New("task ownership lost")
	}
	return err
}

func (api *mediaAPI) runOneTask(parent context.Context) error {
	run, err := api.claimTask(parent)
	if err != nil || run == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(run.Timeout)*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, stop := context.WithTimeout(ctx, 3*time.Second)
				err := api.renewTaskLease(renewCtx, run)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	err = api.executeTask(ctx, run)
	cancel()
	<-done
	if err != nil && parent.Err() == nil {
		return api.failTask(parent, run)
	}
	return err
}

func (api *mediaAPI) executeTask(ctx context.Context, run *claimedTask) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var count int64
	switch run.Key {
	case "infrastructure.health":
		err = api.ready(ctx)
	case "library.scan":
		var files int
		files, err = scanInTransaction(ctx, tx, api.root, api.serverID, api.integrationSnapshot().drive)
		count = int64(files)
	case "library.incremental":
		var files int
		files, err = scanAllSources(ctx, tx, api.root, api.serverID, true, api.integrationSnapshot().drive)
		count = int64(files)
	case "sessions.cleanup":
		result, deleteErr := tx.Exec(ctx, `DELETE FROM panelio_media.sessions
			WHERE server_id=$1 AND expires_at<clock_timestamp()-interval '1 day'`, api.serverID)
		err = deleteErr
		if err == nil {
			count = result.RowsAffected()
		}
	case "storage.qb":
		err = api.enqueueCompletedQBFiles(ctx)
	case "logs.cleanup":
		config, _, readErr := api.systemConfig(ctx)
		err = readErr
		if err == nil {
			result, deleteErr := tx.Exec(ctx, `DELETE FROM panelio_media.system_logs WHERE server_id=$1 AND created_at<clock_timestamp()-$2*interval '1 day'`, api.serverID, config.LogDays)
			err = deleteErr
			count = result.RowsAffected()
		}
	default:
		err = errors.New("unknown task")
	}
	if err != nil {
		return err
	}
	// The task's changes and ownership-checked completion commit together.
	result, err := tx.Exec(ctx, `UPDATE panelio_media.task_runs SET status='completed',result_code='completed',
		result_count=$4,finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL
		WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running'
		AND lease_until>clock_timestamp()`, api.serverID, run.ID, run.Owner, count)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return errors.New("task ownership lost")
	}
	return tx.Commit(ctx)
}

func (api *mediaAPI) failTask(parent context.Context, run *claimedTask) error {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	status := "failed"
	if run.Attempts < run.MaxAttempts {
		status = "queued"
	}
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.task_runs SET status=$4,result_code='execution_failed',
		available_at=clock_timestamp()+interval '5 seconds',
		finished_at=CASE WHEN $4='failed' THEN clock_timestamp() ELSE NULL END,
		owner_token=NULL,lease_until=NULL
		WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running'
		AND lease_until>clock_timestamp()`, api.serverID, run.ID, run.Owner, status)
	return err
}
