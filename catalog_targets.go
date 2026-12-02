package main

import (
	"context"
	"github.com/jackc/pgx/v5"
	"strings"
)

type catalogRows interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func (api *mediaAPI) targetCatalogItemIDs(ctx context.Context, db catalogRows, library, source int64, directory *string, itemID int64) ([]int64, string, error) {
	dir := ""
	if directory != nil {
		dir = *directory
	}
	rows, err := db.Query(ctx, `SELECT i.id,i.title FROM panelio_media.items i WHERE i.server_id=$1 AND i.available AND ($3::bigint=0 OR i.id=$3) AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=i.server_id AND e.item_id=i.id AND l.id=$2 AND s.enabled AND l.enabled AND ($4::bigint=0 OR s.id=$4) AND (NOT $5 OR $6='' OR e.directory_path=$6 OR starts_with(e.directory_path,$6||'/'))) ORDER BY i.id`, api.serverID, library, itemID, source, directory != nil, dir)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	ids := []int64{}
	name := ""
	for rows.Next() {
		var id int64
		var title string
		if err = rows.Scan(&id, &title); err != nil {
			return nil, "", err
		}
		ids = append(ids, id)
		if itemID > 0 {
			name = title
		}
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}
	if len(ids) == 0 {
		return nil, "", pgx.ErrNoRows
	}
	if directory != nil {
		name = strings.TrimSpace(*directory)
		if name == "" {
			name = "来源根目录"
		}
	}
	return ids, name, nil
}

const catalogScrapeEligibility = `i.server_id=$1 AND i.available AND i.id>$3
 AND (($4::bigint>0 AND i.id=$4) OR ($4=0 AND NOT i.metadata_locked AND ($7 OR i.metadata_state<>'matched')
 AND (NOT $5 OR EXISTS(SELECT 1 FROM panelio_media.scrape_job_items j WHERE j.server_id=i.server_id AND j.job_id=$6 AND j.item_id=i.id))
 AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
 JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
 WHERE e.server_id=i.server_id AND e.item_id=i.id AND l.id=$2 AND s.enabled AND l.enabled AND ($8::bigint=0 OR s.id=$8))))`
