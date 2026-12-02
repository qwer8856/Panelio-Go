package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

var workKeyPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

const libraryWorkSelect = `SELECT work_key,min(source_id) AS source_id,min(source_name) AS source_name,min(source_kind) AS source_kind,
 min(work_directory) AS directory,min(item_id) AS first_item_id,
 coalesce(max(nullif(matched_title,'')),nullif(regexp_replace(min(work_directory),'^.*/',''),''),nullif(regexp_replace(min(nullif(display_path,'')),'^.*/',''),''),min(filename)) AS title,
 coalesce(max(metadata->>'original_title'),max(metadata->>'original_name'),'') AS original_title,
 coalesce(max(poster_path),'') AS poster_path,coalesce(max(media_type),'') AS media_type,
 coalesce(max(tmdb_id),0) AS tmdb_id,coalesce(max(provider),'') AS provider,
 coalesce(max(substring(coalesce(nullif(metadata->>'release_date',''),metadata->>'first_air_date','') from 1 for 4)),'') AS year,
 max(CASE WHEN jsonb_typeof(metadata->'vote_average')='number' THEN (metadata->>'vote_average')::double precision ELSE 0 END) AS rating,
 count(*) AS file_count,count(*) FILTER(WHERE metadata_state='matched') AS matched_count,
 bool_or(metadata_locked) AS overridden,max(matched_at) AS synced_at,max(modified_at) AS modified_at,
 coalesce((array_agg(metadata ORDER BY matched_at DESC NULLS LAST) FILTER(WHERE metadata IS NOT NULL))[1],'{}') AS metadata
 FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 GROUP BY work_key`

func (api *mediaAPI) queryLibraryWorks(ctx context.Context, library int64, q, sortKey string, missing, overridden bool, limit, offset int) ([]map[string]any, int64, error) {
	order := map[string]string{"updated": "synced_at DESC NULLS LAST,modified_at DESC", "release": "year DESC", "rating": "rating DESC", "title": "title", "episode": "title"}[sortKey]
	if order == "" {
		order = "synced_at DESC NULLS LAST,modified_at DESC"
	}
	from := ` FROM (` + libraryWorkSelect + `) w WHERE ($3='' OR strpos(lower(title||' '||original_title||' '||tmdb_id::text),lower($3))>0) AND (NOT $4 OR poster_path='') AND (NOT $5 OR overridden)`
	var total int64
	err := api.db.QueryRow(ctx, `SELECT count(*)`+from, api.serverID, library, q, missing, overridden).Scan(&total)
	if err != nil {
		return nil, 0, err
	}
	rows, err := api.db.Query(ctx, `SELECT *`+from+` ORDER BY `+order+`,work_key LIMIT $6 OFFSET $7`, api.serverID, library, q, missing, overridden, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	return items, total, err
}
func (api *mediaAPI) libraryWorks(w http.ResponseWriter, r *http.Request, user mediaUser) {
	library, ok := requestID(w, r)
	if !ok {
		return
	}
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	sortKey := r.URL.Query().Get("sort")
	if len(q) > 200 || !allowedFilter(sortKey, "", "updated", "release", "rating", "title", "episode") {
		writeError(w, 400, "invalid_catalog_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	items, total, err := api.queryLibraryWorks(ctx, library, q, sortKey, r.URL.Query().Get("missing_cover") == "true", r.URL.Query().Get("overridden") == "true", limit, offset)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"works": items, "total": total, "limit": limit, "offset": offset})
	}
}
func (api *mediaAPI) libraryWorkDetail(w http.ResponseWriter, r *http.Request, user mediaUser) {
	library, ok := requestID(w, r)
	if !ok {
		return
	}
	key := r.PathValue("work")
	if !workKeyPattern.MatchString(key) {
		writeError(w, 400, "invalid_library_work")
		return
	}
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT * FROM (`+libraryWorkSelect+`) w WHERE work_key=$3`, api.serverID, library, key)
	if catalogError(w, err) {
		return
	}
	work, err := pgx.CollectOneRow(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	season := -1
	if text := r.URL.Query().Get("season"); text != "" {
		value, e := strconv.Atoi(text)
		if e != nil || value < 0 || value > 10000 {
			writeError(w, 400, "invalid_catalog_filter")
			return
		}
		season = value
	}
	var fileTotal int64
	err = api.db.QueryRow(ctx, `SELECT count(*) FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 AND ($4=-1 OR coalesce(season,1)=$4)`, api.serverID, library, key, season).Scan(&fileTotal)
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT item_id AS id,filename,source_path,directory_path,source_id,source_name,source_kind,root_path,display_path,size_bytes,modified_at,metadata_state,metadata_locked,metadata_revision,season,episode,episode_data,duration_ms,matched_at FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 AND ($6=-1 OR coalesce(season,1)=$6) ORDER BY season NULLS LAST,episode NULLS LAST,source_path,item_id LIMIT $4 OFFSET $5`, api.serverID, library, key, limit, offset, season)
	if catalogError(w, err) {
		return
	}
	files, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT coalesce(season,1) AS season,count(*) AS file_count,count(DISTINCT episode) AS episode_count FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 GROUP BY season ORDER BY season`, api.serverID, library, key)
	if catalogError(w, err) {
		return
	}
	seasons, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT st.id,st.item_id,st.name,st.language,st.format,octet_length(st.content) AS size_bytes FROM panelio_media.subtitles st WHERE st.server_id=$1 AND EXISTS(SELECT 1 FROM panelio_media.library_work_items wi WHERE wi.server_id=st.server_id AND wi.item_id=st.item_id AND wi.library_id=$2 AND wi.work_key=$3) ORDER BY st.id DESC LIMIT 100`, api.serverID, library, key)
	if catalogError(w, err) {
		return
	}
	subtitles, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"work": work, "files": files, "seasons": seasons, "subtitles": subtitles, "offset": offset, "limit": limit, "file_total": fileTotal})
	}
}

func embyWorkID(library int64, key string) string {
	return "work-" + strconv.FormatInt(library, 10) + "-" + key
}
func parseEmbyWorkID(text string) (library int64, key string, season *int, ok bool) {
	parts := strings.Split(text, "-")
	if len(parts) != 3 && len(parts) != 4 {
		return
	}
	if parts[0] != "work" && parts[0] != "season" {
		return
	}
	library, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || library < 1 || !workKeyPattern.MatchString(parts[2]) {
		return 0, "", nil, false
	}
	key = parts[2]
	if parts[0] == "season" {
		if len(parts) != 4 {
			return 0, "", nil, false
		}
		n, e := strconv.Atoi(parts[3])
		if e != nil || n < 0 {
			return 0, "", nil, false
		}
		season = &n
	} else if len(parts) != 3 {
		return 0, "", nil, false
	}
	return library, key, season, true
}
func mapNumber(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int32:
		return int64(x)
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}
func (api *mediaAPI) embyWorkDTO(library int64, work map[string]any) map[string]any {
	key, _ := work["work_key"].(string)
	kind := "Series"
	isFolder := true
	id := embyWorkID(library, key)
	if work["media_type"] != "tv" {
		kind = "Movie"
		isFolder = false
		id = strconv.FormatInt(mapNumber(work["first_item_id"]), 10)
	}
	dto := map[string]any{"Id": id, "Name": work["title"], "ServerId": embyUUID(api.serverID), "ParentId": libraryCollectionID(library), "Type": kind, "IsFolder": isFolder, "ChildCount": work["file_count"], "CommunityRating": work["rating"], "MediaType": "Video"}
	if year, e := strconv.Atoi(fmt.Sprint(work["year"])); e == nil && year > 0 {
		dto["ProductionYear"] = year
	}
	if provider, _ := work["provider"].(string); provider == "tmdb" && mapNumber(work["tmdb_id"]) > 0 {
		dto["ProviderIds"] = map[string]any{"Tmdb": strconv.FormatInt(mapNumber(work["tmdb_id"]), 10)}
	}
	if poster, _ := work["poster_path"].(string); poster != "" {
		dto["ImageTags"] = map[string]string{"Primary": cacheKey(poster)[:16]}
	}
	if meta, ok := work["metadata"].(map[string]any); ok {
		dto["Overview"] = meta["overview"]
	}
	return dto
}
