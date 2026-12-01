package main

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

func googleShareFileID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if googleFileIDPattern.MatchString(value) {
		return value, nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "drive.google.com") || parsed.User != nil || parsed.Fragment != "" {
		return "", errors.New("unsupported share link")
	}
	var id string
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) >= 3 && parts[0] == "file" && parts[1] == "d" {
		id = parts[2]
	} else if parsed.Path == "/open" || parsed.Path == "/uc" {
		id = parsed.Query().Get("id")
	}
	if !googleFileIDPattern.MatchString(id) {
		return "", errors.New("share must reference a single Drive file")
	}
	return id, nil
}
func (api *mediaAPI) registerFileOperationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/admin/shares/resolve", api.protect(true, api.resolveGoogleShare))
	mux.HandleFunc("GET /api/v1/admin/files", api.protect(true, api.listOperationFiles))
}
func (api *mediaAPI) resolveGoogleShare(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Link string `json:"link"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len(input.Link) > 2048 {
		writeError(w, 400, "invalid_google_share")
		return
	}
	id, err := googleShareFileID(input.Link)
	if err != nil {
		writeError(w, 400, "invalid_google_share")
		return
	}
	runtime := api.integrationSnapshot()
	if runtime.drive == nil || !runtime.drive.enabled() {
		writeError(w, 409, "google_drive_not_configured")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	file, err := runtime.drive.getFile(ctx, id)
	if err != nil {
		integrationError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"file": file, "action": "download_to_local_transfer", "remote_copy_supported": false})
}
func (api *mediaAPI) listOperationFiles(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	rootName := r.URL.Query().Get("root")
	if rootName == "" {
		rootName = "media"
	}
	directory := r.URL.Query().Get("path")
	if directory == "" {
		directory = "."
	}
	if !validSourcePath(directory) {
		writeError(w, 400, "invalid_file_path")
		return
	}
	runtime := api.integrationSnapshot()
	roots := map[string]*os.Root{"media": api.root, "transfer": runtime.transferRoot, "downloads": runtime.qbRoot, "organized": api.organizedRoot}
	root, exists := roots[rootName]
	if !exists {
		writeError(w, 400, "invalid_file_root")
		return
	}
	if root == nil {
		writeError(w, 409, "file_root_unavailable")
		return
	}
	file, err := root.Open(directory)
	if err != nil {
		writeError(w, 409, "file_directory_unavailable")
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || !stat.IsDir() {
		writeError(w, 409, "file_directory_unavailable")
		return
	}
	entries, err := file.ReadDir(10001)
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, 409, "file_directory_unavailable")
		return
	}
	truncated := len(entries) > 10000
	if truncated {
		entries = entries[:10000]
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return entries[i].Name() < entries[j].Name()
	})
	type entry struct {
		Name      string    `json:"name"`
		Path      string    `json:"path"`
		Directory bool      `json:"directory"`
		Symlink   bool      `json:"symlink"`
		Size      int64     `json:"size_bytes"`
		Modified  time.Time `json:"modified_at"`
	}
	output := make([]entry, 0)
	for _, child := range entries[min(offset, len(entries)):min(offset+limit, len(entries))] {
		info, err := child.Info()
		if err != nil {
			writeError(w, 409, "file_directory_unavailable")
			return
		}
		output = append(output, entry{child.Name(), path.Join(directory, child.Name()), child.IsDir(), child.Type()&os.ModeSymlink != 0, info.Size(), info.ModTime()})
	}
	writeJSON(w, 200, map[string]any{"root": rootName, "path": directory, "files": output, "total": len(entries), "truncated": truncated, "read_only": true})
}
