package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

func embyPage(r *http.Request) (limit, offset int, ok bool) {
	limit, offset = 100, 0
	var err error
	if s := r.URL.Query().Get("Limit"); s != "" {
		limit, err = strconv.Atoi(s)
		if err != nil || limit < 1 || limit > 500 {
			return 0, 0, false
		}
	}
	if s := r.URL.Query().Get("StartIndex"); s != "" {
		offset, err = strconv.Atoi(s)
		if err != nil || offset < 0 || offset > 1000000 {
			return 0, 0, false
		}
	}
	return limit, offset, true
}
func (api *mediaAPI) embyWork(ctx context.Context, library int64, key string) (map[string]any, error) {
	rows, err := api.db.Query(ctx, `SELECT * FROM (`+libraryWorkSelect+`) w WHERE work_key=$3`, api.serverID, library, key)
	if err != nil {
		return nil, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToMap)
}
func (api *mediaAPI) embySeasonDTO(library int64, key string, season int, count int64, work map[string]any) map[string]any {
	dto := api.embyWorkDTO(library, work)
	dto["Id"] = "season-" + strconv.FormatInt(library, 10) + "-" + key + "-" + strconv.Itoa(season)
	dto["ParentId"] = embyWorkID(library, key)
	dto["SeriesId"] = embyWorkID(library, key)
	dto["SeriesName"] = work["title"]
	dto["Type"] = "Season"
	dto["Name"] = "第 " + strconv.Itoa(season) + " 季"
	dto["IndexNumber"] = season
	dto["ChildCount"] = count
	dto["IsFolder"] = true
	return dto
}
func (api *mediaAPI) embyLibraryChildren(w http.ResponseWriter, r *http.Request, user mediaUser, parent string) bool {
	library, key, season, isWork := parseEmbyWorkID(parent)
	include := r.URL.Query().Get("IncludeItemTypes")
	grouped := strings.HasPrefix(parent, "library-") && (!strings.EqualFold(r.URL.Query().Get("Recursive"), "true") || strings.Contains(include, "Series"))
	if !isWork && !grouped {
		return false
	}
	if grouped {
		var err error
		library, err = strconv.ParseInt(strings.TrimPrefix(parent, "library-"), 10, 64)
		if err != nil || library < 1 {
			writeError(w, 400, "invalid_item_filter")
			return true
		}
	}
	limit, offset, ok := embyPage(r)
	if !ok {
		writeError(w, 400, "invalid_item_filter")
		return true
	}
	search := r.URL.Query().Get("SearchTerm")
	if len(search) > 200 {
		writeError(w, 400, "invalid_item_filter")
		return true
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	items := []map[string]any{}
	var total int64
	if grouped {
		// Filters are applied before pagination so record counts remain accurate.
		from := ` FROM (` + libraryWorkSelect + `) w WHERE ($3='' OR strpos(lower(title||' '||original_title),lower($3))>0) AND ($4='' OR (media_type='tv' AND strpos($4,'Series')>0) OR (media_type<>'tv' AND strpos($4,'Movie')>0))`
		err := api.db.QueryRow(ctx, `SELECT count(*)`+from, api.serverID, library, search, include).Scan(&total)
		if catalogError(w, err) {
			return true
		}
		rows, err := api.db.Query(ctx, `SELECT *`+from+` ORDER BY title,work_key LIMIT $5 OFFSET $6`, api.serverID, library, search, include, limit, offset)
		if catalogError(w, err) {
			return true
		}
		works, err := pgx.CollectRows(rows, pgx.RowToMap)
		if catalogError(w, err) {
			return true
		}
		for _, work := range works {
			items = append(items, api.embyWorkDTO(library, work))
		}
	} else {
		work, err := api.embyWork(ctx, library, key)
		if embyWorkError(w, err) {
			return true
		}
		recursive := strings.EqualFold(r.URL.Query().Get("Recursive"), "true")
		if season == nil && !recursive {
			rows, err := api.db.Query(ctx, `SELECT coalesce(season,1) AS season,count(*) AS count FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 GROUP BY coalesce(season,1) ORDER BY season`, api.serverID, library, key)
			if catalogError(w, err) {
				return true
			}
			seasons, err := pgx.CollectRows(rows, pgx.RowToMap)
			if catalogError(w, err) {
				return true
			}
			total = int64(len(seasons))
			for i, s := range seasons {
				if i >= offset && i < offset+limit {
					items = append(items, api.embySeasonDTO(library, key, int(mapNumber(s["season"])), mapNumber(s["count"]), work))
				}
			}
		} else {
			n := -1
			if season != nil {
				n = *season
			}
			where := ` FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 AND ($4::integer=-1 OR coalesce(season,1)=$4) AND ($5='' OR strpos(lower(filename),lower($5))>0)`
			err = api.db.QueryRow(ctx, `SELECT count(*)`+where, api.serverID, library, key, n, search).Scan(&total)
			if catalogError(w, err) {
				return true
			}
			rows, err := api.db.Query(ctx, `SELECT item_id,coalesce(season,1) AS season,coalesce(episode,0) AS episode,coalesce(episode_data->>'name',filename) AS episode_title`+where+` ORDER BY season,episode,source_path,item_id LIMIT $6 OFFSET $7`, api.serverID, library, key, n, search, limit, offset)
			if catalogError(w, err) {
				return true
			}
			files, err := pgx.CollectRows(rows, pgx.RowToMap)
			if catalogError(w, err) {
				return true
			}
			for _, file := range files {
				item, e := api.loadEmbyItem(ctx, user, mapNumber(file["item_id"]))
				if catalogError(w, e) {
					return true
				}
				ud, e := api.embyUserData(ctx, user.ID, item.id)
				if catalogError(w, e) {
					return true
				}
				dto := embyItemDTO(item, api.serverID, ud)
				sn := int(mapNumber(file["season"]))
				dto["Name"] = file["episode_title"]
				dto["IndexNumber"] = file["episode"]
				dto["ParentIndexNumber"] = sn
				dto["SeriesId"] = embyWorkID(library, key)
				dto["SeriesName"] = work["title"]
				dto["SeasonId"] = "season-" + strconv.FormatInt(library, 10) + "-" + key + "-" + strconv.Itoa(sn)
				dto["ParentId"] = dto["SeasonId"]
				items = append(items, dto)
			}
		}
	}
	writeJSON(w, 200, map[string]any{"Items": items, "TotalRecordCount": total, "StartIndex": offset, "ServerId": embyUUID(api.serverID)})
	return true
}
func (api *mediaAPI) embyShowChildren(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	library, key, _, ok := parseEmbyWorkID(r.PathValue("itemID"))
	if !ok {
		writeError(w, 404, "item_not_found")
		return
	}
	parent := embyWorkID(library, key)
	q := r.URL.Query()
	if strings.HasSuffix(strings.ToLower(r.URL.Path), "/episodes") {
		if n := q.Get("Season"); n != "" {
			number, err := strconv.Atoi(n)
			if err != nil || number < 0 {
				writeError(w, 400, "invalid_item_filter")
				return
			}
			parent = "season-" + strconv.FormatInt(library, 10) + "-" + key + "-" + strconv.Itoa(number)
		} else {
			q.Set("Recursive", "true")
		}
	} else {
		q.Set("Recursive", "false")
	}
	r.URL.RawQuery = q.Encode()
	api.embyLibraryChildren(w, r, user, parent)
}
func (api *mediaAPI) embyWorkGet(w http.ResponseWriter, r *http.Request, user mediaUser) bool {
	library, key, season, ok := parseEmbyWorkID(r.PathValue("itemID"))
	if !ok {
		return false
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	work, err := api.embyWork(ctx, library, key)
	if embyWorkError(w, err) {
		return true
	}
	dto := api.embyWorkDTO(library, work)
	if season != nil {
		var count int64
		err = api.db.QueryRow(ctx, `SELECT count(*) FROM panelio_media.library_work_items WHERE server_id=$1 AND library_id=$2 AND work_key=$3 AND coalesce(season,1)=$4`, api.serverID, library, key, *season).Scan(&count)
		if catalogError(w, err) {
			return true
		}
		if count == 0 {
			writeError(w, 404, "item_not_found")
			return true
		}
		dto = api.embySeasonDTO(library, key, *season, count, work)
	}
	writeJSON(w, 200, dto)
	return true
}
func (api *mediaAPI) embyLibraryImage(w http.ResponseWriter, r *http.Request, user mediaUser) bool {
	text := r.PathValue("itemID")
	if strings.HasPrefix(text, "library-") {
		id, err := strconv.ParseInt(strings.TrimPrefix(text, "library-"), 10, 64)
		var enabled bool
		if err == nil {
			err = api.db.QueryRow(r.Context(), `SELECT enabled FROM panelio_media.libraries WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&enabled)
		}
		if err != nil || !enabled {
			writeError(w, 404, "image_unavailable")
			return true
		}
		r.SetPathValue("id", strconv.FormatInt(id, 10))
		api.libraryCover(w, r, user)
		return true
	}
	library, key, _, ok := parseEmbyWorkID(text)
	if !ok {
		return false
	}
	work, err := api.embyWork(r.Context(), library, key)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "item_not_found")
		return true
	}
	if catalogError(w, err) {
		return true
	}
	poster, _ := work["poster_path"].(string)
	if poster == "" {
		writeError(w, 404, "image_unavailable")
		return true
	}
	api.serveTMDBImage(w, r, "w500", poster)
	return true
}

func embyWorkError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "item_not_found")
		return true
	}
	return catalogError(w, err)
}
