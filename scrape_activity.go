package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type scrapeObserverKey struct{}
type scrapeObserver func(phase, provider, code string) error

func (api *mediaAPI) catalogLogPath(kind, relative, sourceName, sourceRoot, sourcePath string) string {
	if kind == "google_drive" {
		return fmt.Sprintf("Google Drive「%s」[folder:%s]/%s", sourceName, sourceRoot, strings.TrimPrefix(sourcePath, "/"))
	}
	return filepath.ToSlash(filepath.Join(api.root.Name(), relative))
}
func (api *mediaAPI) scrapeLogPath(ctx context.Context, job *catalogJob, item *scrapeWork) (string, error) {
	var kind, relative, name, root, sourcePath string
	err := api.db.QueryRow(ctx, `SELECT i.storage_kind,i.relative_path,coalesce(s.name,''),coalesce(s.root_path,''),coalesce(s.source_path,i.remote_path)
		FROM panelio_media.items i LEFT JOIN LATERAL(SELECT s.name,s.root_path,e.source_path FROM panelio_media.source_entries e
		JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
		WHERE e.server_id=i.server_id AND e.item_id=i.id AND ($3::bigint=0 OR s.library_id=$3) AND ($4::bigint=0 OR s.id=$4) ORDER BY s.id LIMIT 1) s ON true
		WHERE i.server_id=$1 AND i.id=$2`, api.serverID, item.id, job.Payload.LibraryID, job.Payload.SourceID).Scan(&kind, &relative, &name, &root, &sourcePath)
	if err != nil {
		return "", err
	}
	return api.catalogLogPath(kind, relative, name, root, sourcePath), nil
}

type catalogOutputEvent struct {
	ItemID                     *int64
	Source, Destination, Phase string
}

func copyCatalogOutputEvents(ctx context.Context, tx pgx.Tx, serverID, jobID int64, events []catalogOutputEvent) error {
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"panelio_media", "catalog_job_events"}, []string{"server_id", "job_id", "item_id", "filename", "destination_path", "phase"},
		pgx.CopyFromSlice(len(events), func(i int) ([]any, error) {
			e := events[i]
			return []any{serverID, jobID, e.ItemID, e.Source, e.Destination, e.Phase}, nil
		}))
	return err
}
func (api *mediaAPI) recordCatalogOutput(ctx context.Context, job *catalogJob, events []catalogOutputEvent) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	if err = copyCatalogOutputEvents(ctx, tx, api.serverID, job.ID, events); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func observeScrape(ctx context.Context, phase, provider, code string) error {
	if observer, ok := ctx.Value(scrapeObserverKey{}).(scrapeObserver); ok {
		return observer(phase, provider, code)
	}
	return nil
}

func scrapeErrorCode(err error) string {
	var provider *providerError
	if errors.As(err, &provider) {
		return provider.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "scrape_timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "scrape_interrupted"
	}
	return "execution_failed"
}

func catalogEvent(ctx context.Context, tx pgx.Tx, serverID, jobID int64, itemID *int64, filename, phase, provider, code string) error {
	_, err := tx.Exec(ctx, `INSERT INTO panelio_media.catalog_job_events(server_id,job_id,item_id,filename,phase,provider,code)
        VALUES($1,$2,$3,$4,$5,$6,$7)`, serverID, jobID, itemID, filename, phase, provider, code)
	return err
}

func (api *mediaAPI) scrapeActivity(ctx context.Context, job *catalogJob, item *scrapeWork, status, phase, provider, code string) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	filename := item.logPath
	if filename == "" {
		filename = item.filename
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.scrape_job_items(server_id,job_id,item_id,filename,status,phase,provider,error_code,attempt)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)
        ON CONFLICT(server_id,job_id,item_id) DO UPDATE SET status=EXCLUDED.status,phase=EXCLUDED.phase,
        provider=EXCLUDED.provider,error_code=EXCLUDED.error_code,attempt=EXCLUDED.attempt,updated_at=clock_timestamp()`,
		api.serverID, job.ID, item.id, filename, status, phase, provider, code, job.Attempts)
	if err == nil {
		err = catalogEvent(ctx, tx, api.serverID, job.ID, &item.id, filename, phase, provider, code)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Commit the final file status together with metadata and the resumable cursor.
func (api *mediaAPI) finishScrapeActivity(ctx context.Context, tx pgx.Tx, job *catalogJob, id int64, status, provider, title string) error {
	var filename string
	err := tx.QueryRow(ctx, `UPDATE panelio_media.scrape_job_items SET status=$4,phase=$4,provider=$5,
        matched_title=$6,error_code='',updated_at=clock_timestamp() WHERE server_id=$1 AND job_id=$2 AND item_id=$3 RETURNING filename`,
		api.serverID, job.ID, id, status, provider, title).Scan(&filename)
	// Older callers can save a match without starting the activity recorder.
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return catalogEvent(ctx, tx, api.serverID, job.ID, &id, filename, status, provider, "")
}

func catalogJobFields() string {
	return `id,kind,payload,status,attempts,result,result_code,created_at,started_at,finished_at,available_at`
}

func (api *mediaAPI) catalogJobDetail(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT `+catalogJobFields()+` FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	job, err := pgx.CollectOneRow(rows, pgx.RowToMap)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "catalog_job_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT status,count(*) AS count FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2 GROUP BY status`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"job": job, "counts": counts})
	}
}

func (api *mediaAPI) catalogJobItems(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.catalogJobActivity(w, r, false)
}
func (api *mediaAPI) catalogJobEvents(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.catalogJobActivity(w, r, true)
}
func (api *mediaAPI) deleteCatalogJob(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	var jobID int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2 AND status IN ('completed','failed','cancelled') FOR UPDATE`, api.serverID, id).Scan(&jobID)
	if catalogError(w, err) {
		return
	}
	// Keep generated STRM records usable after their execution history is cleared.
	_, err = tx.Exec(ctx, `UPDATE panelio_media.strm_exports SET job_id=NULL WHERE server_id=$1 AND job_id=$2`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	tag, err := tx.Exec(ctx, `DELETE FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2 AND status IN ('completed','failed','cancelled')`, api.serverID, id)
	if err == nil && tag.RowsAffected() != 1 {
		err = pgx.ErrNoRows
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "catalog_job_controlled")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}
func (api *mediaAPI) catalogJobActivity(w http.ResponseWriter, r *http.Request, events bool) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	status, q := r.URL.Query().Get("status"), strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 256 || (status != "" && status != "queued" && status != "running" && status != "completed" && status != "review" && status != "skipped" && status != "failed") {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	before := int64(0)
	if value := r.URL.Query().Get("before"); value != "" {
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if err != nil || before < 1 {
			writeError(w, 400, "invalid_catalog_filter")
			return
		}
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var exists bool
	err := api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.catalog_jobs WHERE server_id=$1 AND id=$2)`, api.serverID, id).Scan(&exists)
	if catalogError(w, err) {
		return
	}
	if !exists {
		writeError(w, 404, "catalog_job_not_found")
		return
	}
	if events {
		rows, err := api.db.Query(ctx, `SELECT id,item_id,filename,destination_path,phase,provider,code,created_at FROM panelio_media.catalog_job_events
            WHERE server_id=$1 AND job_id=$2 AND ($3::bigint=0 OR id<$3) ORDER BY id DESC LIMIT $4`, api.serverID, id, before, limit)
		if catalogError(w, err) {
			return
		}
		data, err := pgx.CollectRows(rows, pgx.RowToMap)
		if !catalogError(w, err) {
			writeJSON(w, 200, map[string]any{"events": data, "limit": limit})
		}
		return
	}
	var total int64
	err = api.db.QueryRow(ctx, `SELECT count(*) FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2
        AND ($3='' OR status=$3) AND ($4='' OR strpos(lower(filename||' '||error_code||' '||matched_title),lower($4))>0)`, api.serverID, id, status, q).Scan(&total)
	if catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT item_id,filename,status,phase,provider,error_code,matched_title,attempt,updated_at
        FROM panelio_media.scrape_job_items WHERE server_id=$1 AND job_id=$2 AND ($3='' OR status=$3)
        AND ($4='' OR strpos(lower(filename||' '||error_code||' '||matched_title),lower($4))>0)
        ORDER BY item_id DESC LIMIT $5 OFFSET $6`, api.serverID, id, status, q, limit, offset)
	if catalogError(w, err) {
		return
	}
	data, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"items": data, "total": total, "limit": limit, "offset": offset})
	}
}
