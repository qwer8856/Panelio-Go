package main

import (
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

func validVirtualDirectory(value string) bool {
	return value == "" || (len(value) <= 16384 && path.Clean(value) == value && !strings.HasPrefix(value, "/") && value != ".." && !strings.HasPrefix(value, "../") && value != "." && !strings.ContainsRune(value, '\\') && !strings.ContainsFunc(value, unicode.IsControl))
}

func strmDirectory(name string, id int64, directory string) string {
	clean := func(value string) string {
		value = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
				return '_'
			}
			return r
		}, value)
		value = strings.Trim(value, " .")
		runes := []rune(value)
		if len(runes) > 100 {
			value = string(runes[:100])
		}
		if value == "" {
			value = "unnamed"
		}
		return value
	}
	result := clean(name) + " [s" + strconv.FormatInt(id, 10) + "]"
	if directory != "" {
		for _, segment := range strings.Split(directory, "/") {
			result += "/" + clean(segment)
		}
	}
	return result
}

type folderSummary struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Count   int    `json:"count"`
	Matched int    `json:"matched"`
}

func childFolders(current string, counts map[string][2]int) []folderSummary {
	collected := map[string]*folderSummary{}
	prefix := current
	if prefix != "" {
		prefix += "/"
	}
	for directory, count := range counts {
		if directory == current || !strings.HasPrefix(directory, prefix) {
			continue
		}
		child := strings.SplitN(strings.TrimPrefix(directory, prefix), "/", 2)[0]
		if child == "" {
			continue
		}
		if collected[child] == nil {
			collected[child] = &folderSummary{Name: child, Path: prefix + child}
		}
		collected[child].Count += count[0]
		collected[child].Matched += count[1]
	}
	out := make([]folderSummary, 0, len(collected))
	for _, folder := range collected {
		out = append(out, *folder)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (api *mediaAPI) catalogFolders(w http.ResponseWriter, r *http.Request, user mediaUser) {
	source, ok := optionalPositiveID(r.URL.Query().Get("source_id"))
	directory := r.URL.Query().Get("directory")
	if !ok || source <= 0 || !validVirtualDirectory(directory) {
		writeError(w, 400, "invalid_catalog_folder")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var name string
	var library int64
	err := api.db.QueryRow(ctx, `SELECT s.name,s.library_id FROM panelio_media.sources s JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE s.server_id=$1 AND s.id=$2 AND s.enabled AND l.enabled`, api.serverID, source).Scan(&name, &library)
	if catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT e.directory_path,count(*),count(*) FILTER(WHERE i.metadata_state='matched') FROM panelio_media.source_entries e
 JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id WHERE e.server_id=$1 AND e.source_id=$2 AND i.available GROUP BY e.directory_path`, api.serverID, source)
	if catalogError(w, err) {
		return
	}
	counts := map[string][2]int{}
	for rows.Next() {
		var dir string
		var count, matched int
		if err = rows.Scan(&dir, &count, &matched); err != nil {
			break
		}
		counts[dir] = [2]int{count, matched}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"source_id": source, "source_name": name, "library_id": library, "directory": directory, "folders": childFolders(directory, counts), "files_here": counts[directory][0], "matched_here": counts[directory][1]})
}

func collectFolderCounts(rows pgx.Rows) (map[string][2]int, error) {
	defer rows.Close()
	counts := map[string][2]int{}
	for rows.Next() {
		var dir string
		var count int
		if err := rows.Scan(&dir, &count); err != nil {
			return nil, err
		}
		counts[dir] = [2]int{count, 0}
	}
	return counts, rows.Err()
}
