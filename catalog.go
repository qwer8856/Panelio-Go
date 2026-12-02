package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var mediaContentTypes = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mkv": "video/x-matroska",
	".webm": "video/webm", ".mov": "video/quicktime", ".ts": "video/mp2t", ".avi": "video/x-msvideo",
}

func seedCatalog(ctx context.Context, tx pgx.Tx, serverID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO panelio_media.libraries(server_id,library_key,name,media_type)
        SELECT $1,'builtin','本地媒体库','mixed' WHERE NOT EXISTS(SELECT 1 FROM panelio_media.library_tombstones WHERE server_id=$1 AND library_key='builtin') ON CONFLICT(server_id,library_key) DO NOTHING`, serverID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path)
        SELECT $1,id,'builtin','默认本地目录','local','.' FROM panelio_media.libraries
        WHERE server_id=$1 AND library_key='builtin' ON CONFLICT(server_id,source_key) DO NOTHING`, serverID)
	return err
}

type scanResult struct {
	Seen      int64 `json:"seen"`
	Added     int64 `json:"added"`
	Changed   int64 `json:"changed"`
	Missing   int64 `json:"missing"`
	Unchanged int64 `json:"unchanged"`
}

func scanLibrary(ctx context.Context, db *pgxpool.Pool, root *os.Root, serverID int64) (int, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	count, err := scanInTransaction(ctx, tx, root, serverID)
	if err != nil {
		return 0, err
	}
	return count, tx.Commit(ctx)
}

func scanInTransaction(ctx context.Context, tx pgx.Tx, root *os.Root, serverID int64, drive ...*driveClient) (int, error) {
	return scanAllSources(ctx, tx, root, serverID, false, drive...)
}

func scanAllSources(ctx context.Context, tx pgx.Tx, root *os.Root, serverID int64, incremental bool, driveClients ...*driveClient) (int, error) {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", -serverID); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT s.id,s.kind FROM panelio_media.sources s JOIN panelio_media.libraries l
	 ON l.server_id=s.server_id AND l.id=s.library_id WHERE s.server_id=$1 AND s.enabled AND l.enabled AND s.kind<>'virtual' ORDER BY s.id`, serverID)
	if err != nil {
		return 0, err
	}
	type catalogSource struct {
		id   int64
		kind string
	}
	var sources []catalogSource
	for rows.Next() {
		var source catalogSource
		if err := rows.Scan(&source.id, &source.kind); err != nil {
			rows.Close()
			return 0, err
		}
		sources = append(sources, source)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	count := 0
	var drive *driveClient
	if len(driveClients) > 0 {
		drive = driveClients[0]
	}
	for _, source := range sources {
		var result scanResult
		if source.kind == "google_drive" {
			if drive == nil || !drive.enabled() {
				return 0, errors.New("Google Drive must be configured to scan Drive media sources")
			}
			result, err = scanDriveSource(ctx, tx, serverID, source.id, drive)
		} else {
			result, err = scanSource(ctx, tx, root, serverID, source.id, incremental)
		}
		if err != nil {
			return 0, err
		}
		count += int(result.Seen)
	}
	return count, nil
}

// Membership is separate from file identity: overlapping libraries share a stable
// local file ID, and removing it from one source cannot remove another source's file.
func refreshAvailability(ctx context.Context, tx pgx.Tx, serverID int64) error {
	_, err := tx.Exec(ctx, `UPDATE panelio_media.items i SET available=x.available FROM
        (SELECT i.id,EXISTS(SELECT 1 FROM panelio_media.source_entries e
          JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
          JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
          WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.enabled AND l.enabled AND s.kind<>'virtual') AS available
         FROM panelio_media.items i WHERE i.server_id=$1) x
        WHERE i.server_id=$1 AND i.id=x.id AND i.available IS DISTINCT FROM x.available`, serverID)
	return err
}

func scanSource(ctx context.Context, tx pgx.Tx, root *os.Root, serverID, sourceID int64, incremental bool) (scanResult, error) {
	var result scanResult
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", -serverID); err != nil {
		return result, err
	}
	var prefix, kind string
	err := tx.QueryRow(ctx, `SELECT s.root_path,s.kind FROM panelio_media.sources s
        JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
        WHERE s.server_id=$1 AND s.id=$2 AND s.enabled AND l.enabled FOR UPDATE OF s,l`, serverID, sourceID).Scan(&prefix, &kind)
	if err != nil {
		return result, err
	}
	if kind != "local" {
		return result, errors.New("source driver unavailable")
	}
	sourceRoot, err := root.OpenRoot(prefix)
	if err != nil {
		return result, err
	}
	defer sourceRoot.Close()
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE IF NOT EXISTS catalog_stage(
        relative_path text PRIMARY KEY,title text NOT NULL,size_bytes bigint NOT NULL,modified_at timestamptz NOT NULL) ON COMMIT DROP;
        TRUNCATE catalog_stage`)
	if err != nil {
		return result, err
	}
	batch := &pgx.Batch{}
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		err := tx.SendBatch(ctx, batch).Close()
		batch = &pgx.Batch{}
		return err
	}
	err = fs.WalkDir(sourceRoot.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		ext := path.Ext(name)
		if !entry.Type().IsRegular() || mediaContentTypes[strings.ToLower(ext)] == "" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO catalog_stage VALUES($1,$2,$3,$4)`, path.Join(prefix, name), strings.TrimSuffix(path.Base(name), ext), info.Size(), info.ModTime().UTC().Truncate(time.Microsecond))
		result.Seen++
		if batch.Len() >= 256 {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		return result, err
	}
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE i.id IS NULL),
        count(*) FILTER(WHERE i.id IS NOT NULL AND (i.size_bytes<>t.size_bytes OR i.modified_at<>t.modified_at)),
        count(*) FILTER(WHERE i.id IS NOT NULL AND i.size_bytes=t.size_bytes AND i.modified_at=t.modified_at)
        FROM catalog_stage t LEFT JOIN panelio_media.items i ON i.server_id=$1 AND i.relative_path=t.relative_path`, serverID).
		Scan(&result.Added, &result.Changed, &result.Unchanged)
	if err != nil {
		return result, err
	}
	err = tx.QueryRow(ctx, `SELECT count(*) FROM panelio_media.source_entries e JOIN panelio_media.items i
        ON i.server_id=e.server_id AND i.id=e.item_id WHERE e.server_id=$1 AND e.source_id=$2
        AND NOT EXISTS(SELECT 1 FROM catalog_stage t WHERE t.relative_path=i.relative_path)`, serverID, sourceID).Scan(&result.Missing)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.items(server_id,relative_path,title,size_bytes,modified_at)
        SELECT $1,relative_path,title,size_bytes,modified_at FROM catalog_stage
        ON CONFLICT(server_id,relative_path) DO UPDATE SET title=EXCLUDED.title,
        size_bytes=EXCLUDED.size_bytes,modified_at=EXCLUDED.modified_at
        WHERE NOT $2 OR items.title IS DISTINCT FROM EXCLUDED.title OR items.size_bytes<>EXCLUDED.size_bytes
        OR items.modified_at<>EXCLUDED.modified_at`, serverID, incremental)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.source_entries e WHERE server_id=$1 AND source_id=$2
        AND NOT EXISTS(SELECT 1 FROM catalog_stage t JOIN panelio_media.items i
        ON i.server_id=$1 AND i.relative_path=t.relative_path WHERE i.id=e.item_id)`, serverID, sourceID)
	if err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.source_entries(server_id,source_id,item_id,source_path)
		SELECT $1,$2,i.id,CASE WHEN $3='.' THEN t.relative_path ELSE substring(t.relative_path from length($3)+2) END FROM catalog_stage t JOIN panelio_media.items i
		ON i.server_id=$1 AND i.relative_path=t.relative_path ON CONFLICT(server_id,source_id,item_id) DO UPDATE SET source_path=EXCLUDED.source_path`, serverID, sourceID, prefix)
	if err != nil {
		return result, err
	}
	if err = refreshAvailability(ctx, tx, serverID); err != nil {
		return result, err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.sources SET last_scan_at=clock_timestamp(),
        last_full_scan_at=CASE WHEN $3 THEN last_full_scan_at ELSE clock_timestamp() END WHERE server_id=$1 AND id=$2`, serverID, sourceID, incremental)
	return result, err
}
