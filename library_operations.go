package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (api *mediaAPI) cancelLibraryJobs(ctx context.Context, library int64) error {
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET status='cancelled',owner_token=NULL,lease_until=NULL,finished_at=clock_timestamp(),result_code='library_changed'
 WHERE server_id=$1 AND status IN ('queued','running','paused') AND ((payload->>'library_id')::bigint=$2 OR (payload->>'source_id')::bigint IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2))`, api.serverID, library)
	return err
}

func (api *mediaAPI) deleteLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Revision int64 `json:"revision"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	var revision int64
	err := api.db.QueryRow(ctx, `SELECT revision FROM panelio_media.libraries WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(204)
		return
	}
	if catalogError(w, err) {
		return
	}
	if revision != input.Revision {
		writeError(w, 409, "catalog_state_conflict")
		return
	}
	// Cancellation is committed before waiting for a scanner's transaction lock.
	// Its heartbeat invalidates the lease, so an in-flight scan rolls back.
	if catalogError(w, api.cancelLibraryJobs(ctx, id)) {
		return
	}
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, -api.serverID)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND revision=$3 FOR UPDATE`, api.serverID, id, input.Revision).Scan(&revision)
	}
	statements := []string{
		`INSERT INTO panelio_media.library_tombstones(server_id,library_key) SELECT server_id,library_key FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 ON CONFLICT DO NOTHING`,
		`UPDATE panelio_media.catalog_jobs SET status='cancelled',owner_token=NULL,lease_until=NULL,finished_at=clock_timestamp(),result_code='library_deleted' WHERE server_id=$1 AND status IN ('queued','running','paused') AND ((payload->>'library_id')::bigint=$2 OR (payload->>'source_id')::bigint IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2))`,
		`DELETE FROM panelio_media.strm_files WHERE server_id=$1 AND export_id IN (SELECT id FROM panelio_media.strm_exports WHERE server_id=$1 AND library_id=$2)`,
		`DELETE FROM panelio_media.strm_exports WHERE server_id=$1 AND library_id=$2`,
		`UPDATE panelio_media.strm_files SET source_id=NULL WHERE server_id=$1 AND source_id IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2)`,
		`DELETE FROM panelio_media.source_entries WHERE server_id=$1 AND source_id IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2)`,
		`DELETE FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2`,
		`DELETE FROM panelio_media.libraries WHERE server_id=$1 AND id=$2`,
	}
	for _, sql := range statements {
		if err == nil {
			_, err = tx.Exec(ctx, sql, api.serverID, id)
		}
	}
	if err == nil {
		err = refreshAvailability(ctx, tx, api.serverID)
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "library_deleted")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}

// Keep existing source identities when only labels change. A path change clears
// that source's index and export references atomically; physical files are never touched.
func (api *mediaAPI) replaceLibrarySources(ctx context.Context, tx pgx.Tx, library int64, inputs []librarySourceInput) error {
	rows, err := tx.Query(ctx, `SELECT id,revision,name,kind,root_path FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 FOR UPDATE`, api.serverID, library)
	if err != nil {
		return err
	}
	type oldSource struct {
		ID, Revision     int64
		Name, Kind, Root string
	}
	old, err := pgx.CollectRows(rows, pgx.RowToStructByPos[oldSource])
	if err != nil {
		return err
	}
	existing := map[int64]oldSource{}
	for _, s := range old {
		existing[s.ID] = s
	}
	keep := []int64{}
	for i, s := range inputs {
		if s.Name == "" {
			s.Name = "来源目录 " + strconv.Itoa(i+1)
		}
		if s.ID == 0 {
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path,display_path) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, api.serverID, library, randomID(), s.Name, s.Kind, s.Root, s.DisplayPath).Scan(&id)
			keep = append(keep, id)
		} else {
			before, found := existing[s.ID]
			if !found || s.Revision != before.Revision {
				return pgx.ErrNoRows
			}
			if before.Kind != s.Kind || before.Root != s.Root {
				if _, err = tx.Exec(ctx, `DELETE FROM panelio_media.source_entries WHERE server_id=$1 AND source_id=$2`, api.serverID, s.ID); err != nil {
					return err
				}
				if _, err = tx.Exec(ctx, `UPDATE panelio_media.strm_exports SET revoked=true WHERE server_id=$1 AND library_id=$2`, api.serverID, library); err != nil {
					return err
				}
			}
			_, err = tx.Exec(ctx, `UPDATE panelio_media.sources SET name=$3,kind=$4,root_path=$5,display_path=$6,revision=revision+1 WHERE server_id=$1 AND id=$2`, api.serverID, s.ID, s.Name, s.Kind, s.Root, s.DisplayPath)
			keep = append(keep, s.ID)
		}
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.strm_exports SET revoked=true WHERE server_id=$1 AND library_id=$2 AND EXISTS(SELECT 1 FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND NOT(id=ANY($3::bigint[])))`, api.serverID, library, keep)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.strm_files SET source_id=NULL WHERE server_id=$1 AND source_id IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND NOT(id=ANY($3::bigint[])))`, api.serverID, library, keep)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.source_entries WHERE server_id=$1 AND source_id IN (SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND NOT(id=ANY($3::bigint[])))`, api.serverID, library, keep)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND NOT(id=ANY($3::bigint[]))`, api.serverID, library, keep)
	return err
}

func (api *mediaAPI) ingestLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	library, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Sources     []int64 `json:"source_ids"`
		Mode        string  `json:"mode"`
		Concurrency int     `json:"concurrency"`
		Key         string  `json:"request_key"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Mode == "" {
		input.Mode = "incremental"
	}
	if input.Sources == nil {
		input.Sources = []int64{}
	}
	if !allowedFilter(input.Mode, "incremental", "overwrite", "full") || len(input.Key) < 16 || len(input.Key) > 128 || strings.ContainsAny(input.Key, "\x00\r\n") {
		writeError(w, 400, "invalid_library_run")
		return
	}
	config, _, err := api.scrapingConfig(r.Context())
	if catalogError(w, err) {
		return
	}
	if input.Concurrency == 0 {
		input.Concurrency = config.Concurrency
	}
	if !validScrapeConcurrency(input.Concurrency) {
		writeError(w, 400, "invalid_scrape_concurrency")
		return
	}
	for _, p := range config.Providers {
		if !api.providerConfigured(p) {
			writeError(w, 409, p+"_not_configured")
			return
		}
	}
	sort.Slice(input.Sources, func(i, j int) bool { return input.Sources[i] < input.Sources[j] })
	raw, _ := json.Marshal(input)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	// Per-library admission lock does not wait behind an unrelated long scanner.
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "ingest:"+strconv.FormatInt(api.serverID, 10)+":"+strconv.FormatInt(library, 10))
	if catalogError(w, err) {
		return
	}
	var existing int64
	var previous string
	err = tx.QueryRow(ctx, `SELECT id,request_hash FROM panelio_media.library_runs WHERE server_id=$1 AND requested_by=$2 AND request_key=$3`, api.serverID, user.ID, input.Key).Scan(&existing, &previous)
	if err == nil {
		if previous != digest {
			writeError(w, 409, "library_run_key_conflict")
			return
		}
		writeJSON(w, 202, map[string]any{"id": existing, "status": "accepted", "existing": true})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) && catalogError(w, err) {
		return
	}
	var revision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled AND kind='physical' FOR SHARE`, api.serverID, library).Scan(&revision)
	if catalogError(w, err) {
		return
	}
	rows, err := tx.Query(ctx, `SELECT id,revision,root_path,display_path,kind FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND enabled AND kind<>'virtual' AND (cardinality($3::bigint[])=0 OR id=ANY($3::bigint[])) ORDER BY id FOR SHARE`, api.serverID, library, input.Sources)
	if catalogError(w, err) {
		return
	}
	type source struct {
		ID, Revision        int64
		Root, Display, Kind string
	}
	sources, err := pgx.CollectRows(rows, pgx.RowToStructByPos[source])
	if catalogError(w, err) {
		return
	}
	if len(sources) == 0 || len(input.Sources) > 0 && len(sources) != len(input.Sources) {
		writeError(w, 409, "library_sources_unavailable")
		return
	}
	for _, s := range sources {
		if s.Kind == "google_drive" && !api.integrationSnapshot().drive.enabled() {
			writeError(w, 409, "google_drive_not_configured")
			return
		}
	}
	var run int64
	providers, _ := json.Marshal(config.Providers)
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.library_runs(server_id,library_id,requested_by,request_key,request_hash,mode,concurrency,providers) VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, api.serverID, library, user.ID, input.Key, digest, input.Mode, input.Concurrency, providers).Scan(&run)
	jobs := []int64{}
	for _, s := range sources {
		if err != nil {
			break
		}
		var active bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.catalog_jobs WHERE server_id=$1 AND scope_key=$2 AND status IN ('queued','running','paused'))`, api.serverID, "source:"+strconv.FormatInt(s.ID, 10)).Scan(&active)
		if err != nil {
			break
		}
		if active {
			writeError(w, 409, "library_source_busy")
			return
		}
		kind := "scan_incremental"
		if input.Mode == "full" {
			kind = "scan_full"
		}
		var job int64
		job, err = enqueueCatalogJob(ctx, tx, api.serverID, user.ID, kind, "source:"+strconv.FormatInt(s.ID, 10), catalogPayload{SourceID: s.ID, LibraryID: library, RunID: run, Concurrency: input.Concurrency, Providers: config.Providers, Refresh: input.Mode == "overwrite"})
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.library_run_sources(server_id,run_id,source_id,source_revision,root_path,display_path,scan_job_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, api.serverID, run, s.ID, s.Revision, s.Root, s.Display, job)
		}
		jobs = append(jobs, job)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 202, map[string]any{"id": run, "job_ids": jobs, "status": "queued"})
	}
}

func (api *mediaAPI) enqueueScannedScrape(ctx context.Context, tx pgx.Tx, job *catalogJob) error {
	if job.Payload.RunID == 0 {
		return nil
	}
	var revision, current int64
	var mode string
	var actor int64
	err := tx.QueryRow(ctx, `SELECT rs.source_revision,s.revision,lr.mode,lr.requested_by FROM panelio_media.library_run_sources rs JOIN panelio_media.library_runs lr ON lr.server_id=rs.server_id AND lr.id=rs.run_id JOIN panelio_media.sources s ON s.server_id=rs.server_id AND s.id=rs.source_id WHERE rs.server_id=$1 AND rs.run_id=$2 AND rs.source_id=$3`, api.serverID, job.Payload.RunID, job.Payload.SourceID).Scan(&revision, &current, &mode, &actor)
	if err != nil {
		return err
	}
	if revision != current {
		return errors.New("source changed during library run")
	}
	ids, _, err := api.targetCatalogItemIDs(ctx, tx, job.Payload.LibraryID, job.Payload.SourceID, nil, 0)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	payload := job.Payload
	payload.Targeted = true
	payload.ScopeName = "来源目录"
	payload.Refresh = mode == "overwrite"
	next, err := enqueueCatalogJob(ctx, tx, api.serverID, actor, "scrape", "run:"+strconv.FormatInt(payload.RunID, 10)+":"+strconv.FormatInt(payload.SourceID, 10), payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.scrape_job_items(server_id,job_id,item_id,filename,status,phase,attempt) SELECT $1,$2,id,CASE WHEN storage_kind='google_drive' THEN remote_path ELSE relative_path END,'queued','queued',0 FROM panelio_media.items WHERE server_id=$1 AND id=ANY($3::bigint[])`, api.serverID, next, ids)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.library_run_sources SET scrape_job_id=$4 WHERE server_id=$1 AND run_id=$2 AND source_id=$3`, api.serverID, payload.RunID, payload.SourceID, next)
	return err
}

func (api *mediaAPI) libraryRun(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT lr.id,lr.library_id,l.name,lr.mode,lr.concurrency,lr.created_at,
 coalesce(jsonb_agg(jsonb_build_object('source_id',rs.source_id,'path',coalesce(nullif(rs.display_path,''),rs.root_path),'scan_job_id',sj.id,'scan_status',sj.status,'scan_result',sj.result,'scan_code',sj.result_code,'scrape_job_id',cj.id,'scrape_status',cj.status,'scrape_result',cj.result,'scrape_code',cj.result_code) ORDER BY rs.source_id) FILTER(WHERE rs.source_id IS NOT NULL),'[]') AS sources
 FROM panelio_media.library_runs lr JOIN panelio_media.libraries l ON l.server_id=lr.server_id AND l.id=lr.library_id LEFT JOIN panelio_media.library_run_sources rs ON rs.server_id=lr.server_id AND rs.run_id=lr.id LEFT JOIN panelio_media.catalog_jobs sj ON sj.server_id=rs.server_id AND sj.id=rs.scan_job_id LEFT JOIN panelio_media.catalog_jobs cj ON cj.server_id=rs.server_id AND cj.id=rs.scrape_job_id WHERE lr.server_id=$1 AND lr.id=$2 GROUP BY lr.id,l.name`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	item, err := pgx.CollectOneRow(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, item)
	}
}
