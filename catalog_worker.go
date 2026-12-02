package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

type catalogJob struct {
	ID          int64
	Kind, Owner string
	Payload     catalogPayload
	Cursor      int64
	Attempts    int
	Result      scrapeResult
}
type scrapeResult struct {
	Total     int `json:"total"`
	Processed int `json:"processed"`
	Matched   int `json:"matched"`
	Review    int `json:"review"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
}

func (api *mediaAPI) claimCatalogJob(parent context.Context) (*catalogJob, error) {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var job catalogJob
	var payload, result []byte
	err = tx.QueryRow(ctx, `SELECT id,kind,payload,cursor_item_id,attempts,result FROM panelio_media.catalog_jobs WHERE server_id=$1
        AND ((status='queued' AND available_at<=clock_timestamp()) OR (status='running' AND lease_until<=clock_timestamp()))
        ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`, api.serverID).Scan(&job.ID, &job.Kind, &payload, &job.Cursor, &job.Attempts, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if job.Attempts >= 4 {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET status='failed',finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL,result_code='worker_interrupted' WHERE server_id=$1 AND id=$2`, api.serverID, job.ID)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `UPDATE panelio_media.scrape_job_items SET status='failed',phase='job_failed',error_code='worker_interrupted',updated_at=clock_timestamp()
			WHERE server_id=$1 AND job_id=$2 AND status IN ('running','queued')`, api.serverID, job.ID); err != nil {
			return nil, err
		}
		if err = catalogEvent(ctx, tx, api.serverID, job.ID, nil, "", "job_failed", "", "worker_interrupted"); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	if err = json.Unmarshal(payload, &job.Payload); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(result, &job.Result); err != nil {
		return nil, err
	}
	job.Owner = randomID()
	job.Attempts++
	_, err = tx.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET status='running',owner_token=$3,attempts=$4,
        started_at=coalesce(started_at,clock_timestamp()),lease_until=clock_timestamp()+interval '30 seconds'
        WHERE server_id=$1 AND id=$2`, api.serverID, job.ID, job.Owner, job.Attempts)
	if err != nil {
		return nil, err
	}
	if err = catalogEvent(ctx, tx, api.serverID, job.ID, nil, "", "started", "", ""); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &job, nil
}
func (api *mediaAPI) catalogOwned(ctx context.Context, tx pgx.Tx, job *catalogJob) error {
	var id int64
	return tx.QueryRow(ctx, `SELECT id FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2 AND status='running'
        AND owner_token=$3 AND lease_until>clock_timestamp() FOR UPDATE`, api.serverID, job.ID, job.Owner).Scan(&id)
}
func (api *mediaAPI) finishCatalogJob(ctx context.Context, tx pgx.Tx, job *catalogJob, result any) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET status='completed',result=$4,
        result_code=CASE WHEN coalesce(($4::jsonb->>'failed')::integer,0)>0 THEN 'completed_with_errors' ELSE 'completed' END,
        finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND owner_token=$3
        AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, data)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("catalog ownership lost")
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.scrape_job_items SET status='skipped',phase='skipped',updated_at=clock_timestamp()
			WHERE server_id=$1 AND job_id=$2 AND status IN ('queued','running')`, api.serverID, job.ID)
	}
	if err == nil {
		err = catalogEvent(ctx, tx, api.serverID, job.ID, nil, "", "job_completed", "", "")
	}
	return err
}
func (api *mediaAPI) runOneCatalogJob(parent context.Context) error {
	if api.integrationRuntime.Load() != nil {
		if err := api.refreshIntegrationConfig(parent); err != nil {
			return err
		}
	}
	job, err := api.claimCatalogJob(parent)
	if err != nil || job == nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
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
				leaseCtx, stop := context.WithTimeout(ctx, 3*time.Second)
				tag, err := api.db.Exec(leaseCtx, `UPDATE panelio_media.catalog_jobs SET lease_until=clock_timestamp()+interval '30 seconds'
                WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner)
				stop()
				if err != nil || tag.RowsAffected() != 1 {
					cancel()
					return
				}
			}
		}
	}()
	if job.Kind == "scrape" {
		err = api.runScrapeJob(ctx, job)
	} else {
		err = api.runSourceScanJob(ctx, job)
	}
	cancel()
	<-done
	if err == nil || parent.Err() != nil {
		return err
	}
	code, delay := "execution_failed", time.Duration(job.Attempts*job.Attempts)*5*time.Second
	var details []byte
	if job.Kind != "scrape" {
		detail := scanErrorDetail(err)
		code = detail["code"]
		details, _ = json.Marshal(map[string]any{"error": detail})
		log.Printf("catalog_scan_failed server_id=%d job_id=%d source_id=%d code=%s stage=%s folder_id=%s database_code=%s", api.serverID, job.ID, job.Payload.SourceID, code, detail["stage"], detail["folder_id"], detail["database_code"])
	}
	var provider *providerError
	if errors.As(err, &provider) {
		code = provider.Code
		delay = max(delay, provider.RetryAfter)
	}
	failCtx, stop := databaseContext(parent)
	defer stop()
	tx, failErr := api.db.Begin(failCtx)
	if failErr != nil {
		return failErr
	}
	defer tx.Rollback(failCtx)
	tag, failErr := tx.Exec(failCtx, `UPDATE panelio_media.catalog_jobs SET status=CASE WHEN attempts<4 THEN 'queued' ELSE 'failed' END,
        available_at=clock_timestamp()+$4*interval '1 second',result_code=$5,result=result||coalesce($6::jsonb,'{}'::jsonb),
        finished_at=CASE WHEN attempts>=4 THEN clock_timestamp() ELSE NULL END,owner_token=NULL,lease_until=NULL
        WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, delay.Seconds(), code, details)
	if failErr != nil {
		return failErr
	}
	if tag.RowsAffected() == 1 {
		phase, status := "retry_pending", "queued"
		if job.Attempts >= 4 {
			phase, status = "job_failed", "failed"
		}
		_, failErr = tx.Exec(failCtx, `UPDATE panelio_media.scrape_job_items SET status=$4,phase=$3,updated_at=clock_timestamp()
			WHERE server_id=$1 AND job_id=$2 AND status IN ('running','queued')`, api.serverID, job.ID, phase, status)
		if failErr == nil {
			failErr = catalogEvent(failCtx, tx, api.serverID, job.ID, nil, "", phase, "", code)
		}
		if failErr != nil {
			return failErr
		}
	}
	if tag.RowsAffected() == 1 && job.Attempts >= 4 && job.Payload.ItemID > 0 {
		_, failErr = tx.Exec(failCtx, `UPDATE panelio_media.items SET metadata_state='failed' WHERE server_id=$1 AND id=$2 AND metadata_revision=$3 AND metadata_state='pending'`, api.serverID, job.Payload.ItemID, job.Payload.Revision)
		if failErr != nil {
			return failErr
		}
	}
	return tx.Commit(failCtx)
}
func (api *mediaAPI) runSourceScanJob(ctx context.Context, job *catalogJob) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var result scanResult
	var kind string
	if err = tx.QueryRow(ctx, `SELECT kind FROM panelio_media.sources WHERE server_id=$1 AND id=$2`, api.serverID, job.Payload.SourceID).Scan(&kind); err != nil {
		return err
	}
	if kind == "google_drive" {
		runtime := api.integrationSnapshot()
		if runtime.drive == nil || !runtime.drive.enabled() {
			return errors.New("Google Drive is not configured")
		}
		result, err = scanDriveSource(ctx, tx, api.serverID, job.Payload.SourceID, runtime.drive)
	} else {
		result, err = scanSource(ctx, tx, api.root, api.serverID, job.Payload.SourceID, job.Kind == "scan_incremental")
	}
	if err != nil {
		return err
	}
	if err = api.finishCatalogJob(ctx, tx, job, result); err != nil {
		return err
	}
	if err = api.enqueueScannedScrape(ctx, tx, job); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
