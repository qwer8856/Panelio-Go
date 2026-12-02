package main

import (
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Browsing follows source_paths from the scan index. Metadata decorates a real
// folder; equal provider IDs never join folders from different paths or sources.
func (api *mediaAPI) catalogBrowser(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	source, sok := optionalPositiveID(r.URL.Query().Get("source_id"))
	library, lok := optionalPositiveID(r.URL.Query().Get("library_id"))
	directory, kind, query := r.URL.Query().Get("directory"), r.URL.Query().Get("kind"), strings.ToLower(r.URL.Query().Get("q"))
	if !sok || !lok || !validVirtualDirectory(directory) || !allowedFilter(kind, "", "local", "google_drive") || len(query) > 200 || (source == 0 && directory != "") {
		writeError(w, 400, "invalid_catalog_folder")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if source == 0 {
		rows, err := api.db.Query(ctx, `SELECT s.id,s.library_id,l.name AS library_name,s.name,s.kind,s.root_path,coalesce(count(DISTINCT e.item_id) FILTER(WHERE i.available),0) AS item_count FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id LEFT JOIN panelio_media.source_entries e ON e.server_id=s.server_id AND e.source_id=s.id LEFT JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id WHERE s.server_id=$1 AND s.enabled AND l.enabled AND ($2::bigint=0 OR l.id=$2) AND ($3='' OR s.kind=$3) AND ($4='' OR strpos(lower(s.name||' '||l.name||' '||s.root_path),$4)>0) GROUP BY s.id,l.name ORDER BY l.name,s.name`, api.serverID, library, kind, query)
		if catalogError(w, err) {
			return
		}
		sources, err := pgx.CollectRows(rows, pgx.RowToMap)
		if !catalogError(w, err) {
			writeJSON(w, 200, map[string]any{"sources": sources, "folders": []any{}, "directory": "", "total": len(sources), "files_here": 0})
		}
		return
	}
	var sourceName, sourceKind, rootName, libraryName string
	var libraryID int64
	err := api.db.QueryRow(ctx, `SELECT s.name,s.kind,s.root_path,s.library_id,l.name FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE s.server_id=$1 AND s.id=$2 AND s.enabled AND l.enabled AND ($3::bigint=0 OR s.library_id=$3) AND ($4='' OR s.kind=$4)`, api.serverID, source, library, kind).Scan(&sourceName, &sourceKind, &rootName, &libraryID, &libraryName)
	if catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT e.directory_path,i.metadata_state,coalesce(m.provider||':'||m.media_type||':'||m.tmdb_id::text,''),coalesce(c.title,''),coalesce(c.data->>'poster_path',''),coalesce(c.data->>'overview',''),coalesce(m.media_type,'') FROM panelio_media.source_entries e JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language WHERE e.server_id=$1 AND e.source_id=$2 AND i.available AND ($3='' OR e.directory_path=$3 OR starts_with(e.directory_path,$3||'/'))`, api.serverID, source, directory)
	if catalogError(w, err) {
		return
	}
	defer rows.Close()
	type folderInfo struct {
		folderSummary
		identities map[string]bool
		Title      string `json:"matched_title"`
		Poster     string `json:"poster_path"`
		Overview   string `json:"overview"`
		Type       string `json:"media_type"`
	}
	folders := map[string]*folderInfo{}
	filesHere, matchedHere := 0, 0
	prefix := directory
	if prefix != "" {
		prefix += "/"
	}
	current := folderInfo{identities: map[string]bool{}}
	decorate := func(folder *folderInfo, state, identity, title, poster, overview, kind string) {
		folder.Count++
		if state == "matched" {
			folder.Matched++
		}
		if identity != "" {
			folder.identities[identity] = true
		}
		if folder.Poster == "" && picturePattern.MatchString(poster) {
			folder.Poster = poster
			folder.Title = title
			folder.Overview = overview
			folder.Type = kind
		}
	}
	for rows.Next() {
		var dir, state, identity, title, poster, overview, mediaType string
		if err = rows.Scan(&dir, &state, &identity, &title, &poster, &overview, &mediaType); err != nil {
			break
		}
		decorate(&current, state, identity, title, poster, overview, mediaType)
		if dir == directory {
			filesHere++
			if state == "matched" {
				matchedHere++
			}
			continue
		}
		if !strings.HasPrefix(dir, prefix) {
			continue
		}
		name := strings.SplitN(strings.TrimPrefix(dir, prefix), "/", 2)[0]
		folder := folders[name]
		if folder == nil {
			folder = &folderInfo{folderSummary: folderSummary{Name: name, Path: prefix + name}, identities: map[string]bool{}}
			folders[name] = folder
		}
		decorate(folder, state, identity, title, poster, overview, mediaType)
	}
	if err == nil {
		err = rows.Err()
	}
	if catalogError(w, err) {
		return
	}
	out := []folderInfo{}
	for _, folder := range folders {
		if len(folder.identities) != 1 {
			folder.Poster = ""
			folder.Title = ""
			folder.Overview = ""
		}
		if query == "" || strings.Contains(strings.ToLower(folder.Name+" "+folder.Title), query) {
			out = append(out, *folder)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(current.identities) != 1 {
		current.Poster = ""
		current.Title = ""
		current.Overview = ""
	}
	total := len(out)
	start := min(offset, total)
	end := min(start+limit, total)
	writeJSON(w, 200, map[string]any{"source_id": source, "source_name": sourceName, "source_kind": sourceKind, "root_path": rootName, "library_id": libraryID, "library_name": libraryName, "directory": directory, "folders": out[start:end], "total": total, "limit": limit, "offset": offset, "files_here": filesHere, "matched_here": matchedHere, "current": current})
}
