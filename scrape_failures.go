package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) prepareScrapeSnapshot(ctx context.Context, job *catalogJob) error {
	if !job.Payload.Targeted {
		return nil
	}
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.scrape_job_items sj SET status='skipped',phase='skipped',error_code='' WHERE sj.server_id=$1 AND sj.job_id=$6 AND sj.status IN ('queued','running') AND NOT EXISTS(SELECT 1 FROM panelio_media.items i WHERE i.id=sj.item_id AND `+catalogScrapeEligibility+`)`, api.serverID, job.Payload.LibraryID, int64(0), job.Payload.ItemID, true, job.ID, job.Payload.Refresh, job.Payload.SourceID)
	if err != nil {
		return err
	}
	return api.db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE status IN ('completed','review','skipped') OR phase='file_failed'),count(*) FILTER(WHERE status='completed'),count(*) FILTER(WHERE status='review'),count(*) FILTER(WHERE status='skipped'),count(*) FILTER(WHERE phase='file_failed') FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2`, api.serverID, job.ID).Scan(&job.Result.Total, &job.Result.Processed, &job.Result.Matched, &job.Result.Review, &job.Result.Skipped, &job.Result.Failed)
}
func (api *mediaAPI) failScrapeFile(ctx context.Context, job *catalogJob, item scrapeWork) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	code := scrapeErrorCode(item.err)
	_, err = tx.Exec(ctx, `UPDATE panelio_media.scrape_job_items SET status='failed',phase='file_failed',error_code=$4,updated_at=clock_timestamp() WHERE server_id=$1 AND job_id=$2 AND item_id=$3`, api.serverID, job.ID, item.id, code)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.items SET metadata_state='failed' WHERE server_id=$1 AND id=$2 AND metadata_revision=$3 AND NOT metadata_locked`, api.serverID, item.id, item.revision)
	if err != nil {
		return err
	}
	next := job.Result
	next.Processed++
	next.Failed++
	raw, _ := json.Marshal(next)
	_, err = tx.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET cursor_item_id=$3,result=$4 WHERE server_id=$1 AND id=$2 AND owner_token=$5 AND status='running'`, api.serverID, job.ID, item.id, raw, job.Owner)
	if err != nil {
		return err
	}
	if err = catalogEvent(ctx, tx, api.serverID, job.ID, &item.id, item.logPath, "file_failed", "", code); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err == nil {
		job.Result = next
		job.Cursor = item.id
	}
	return err
}
func (api *mediaAPI) retryScrapeFiles(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Items []int64 `json:"item_ids"`
	}
	if !decodeJSONLimit(w, r, &input, 16<<10) {
		return
	}
	if len(input.Items) > 500 {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT payload FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2 AND kind='scrape' AND status IN ('completed','failed','cancelled')`, api.serverID, id).Scan(&raw)
	if catalogError(w, err) {
		return
	}
	var payload catalogPayload
	if json.Unmarshal(raw, &payload) != nil {
		writeError(w, 409, "catalog_state_conflict")
		return
	}
	var library int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled FOR SHARE`, api.serverID, payload.LibraryID).Scan(&library)
	if catalogError(w, err) {
		return
	}
	rows, err := tx.Query(ctx, `SELECT item_id FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2 AND status='failed' AND (cardinality($3::bigint[])=0 OR item_id=ANY($3::bigint[])) ORDER BY item_id`, api.serverID, id, input.Items)
	if catalogError(w, err) {
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if catalogError(w, err) {
		return
	}
	if len(ids) == 0 {
		writeError(w, 409, "catalog_state_conflict")
		return
	}
	payload.RunID = 0
	payload.Targeted = true
	payload.Refresh = true
	payload.ItemID = 0
	payload.TargetItemID = 0
	payload.STRM = nil
	payload.ScopeName = "重试失败文件"
	next, err := enqueueCatalogJob(ctx, tx, api.serverID, user.ID, "scrape", "retry:"+strconv.FormatInt(id, 10), payload)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.scrape_job_items(server_id,job_id,item_id,filename,status,phase) SELECT server_id,$3,item_id,filename,'queued','queued' FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2 AND item_id=ANY($4::bigint[])`, api.serverID, id, next, ids)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 202, map[string]any{"id": next, "status": "queued"})
	}
}
