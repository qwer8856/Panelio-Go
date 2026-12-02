package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type librarySourceInput struct {
	ID          int64  `json:"id"`
	Revision    int64  `json:"revision"`
	DisplayPath string `json:"display_path"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Root        string `json:"root_path"`
}

type libraryEditorInput struct {
	Name      string               `json:"name"`
	MediaType string               `json:"media_type"`
	Enabled   *bool                `json:"enabled"`
	Revision  int64                `json:"revision"`
	Source    *librarySourceInput  `json:"source"`
	Sources   []librarySourceInput `json:"sources"`
	CoverURL  *string              `json:"cover_url"`
	CoverData *string              `json:"cover_data_url"`
}

type libraryCoverInput struct {
	changed bool
	url     string
	content []byte
	mime    string
}

func decodeLibraryEditor(w http.ResponseWriter, r *http.Request, input *libraryEditorInput) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		writeError(w, 400, "invalid_library")
		return false
	}
	if decoder.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid_library")
		return false
	}
	return true
}

func parseLibraryCover(input libraryEditorInput) (libraryCoverInput, bool) {
	cover := libraryCoverInput{changed: input.CoverURL != nil || input.CoverData != nil}
	if input.CoverURL != nil {
		cover.url = strings.TrimSpace(*input.CoverURL)
		if cover.url != "" {
			u, err := url.Parse(cover.url)
			if err != nil || len(cover.url) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(cover.url, "\r\n\x00") {
				return cover, false
			}
		}
	}
	if input.CoverData == nil || *input.CoverData == "" {
		return cover, true
	}
	if cover.url != "" {
		return cover, false
	}
	encoded := strings.SplitN(*input.CoverData, ",", 2)
	if len(encoded) != 2 || (encoded[0] != "data:image/png;base64" && encoded[0] != "data:image/jpeg;base64") || len(encoded[1]) > base64.StdEncoding.EncodedLen(2<<20) {
		return cover, false
	}
	content, err := base64.StdEncoding.Strict().DecodeString(encoded[1])
	if err != nil || len(content) == 0 || len(content) > 2<<20 {
		return cover, false
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 32_000_000 || (format != "jpeg" && format != "png") {
		return cover, false
	}
	cover.content, cover.mime = content, "image/"+format
	return cover, true
}

func (api *mediaAPI) validateLibrarySources(w http.ResponseWriter, input *libraryEditorInput) bool {
	if input.Source != nil {
		if len(input.Sources) != 0 {
			writeError(w, 400, "invalid_source")
			return false
		}
		input.Sources = append(input.Sources, *input.Source)
	}
	if len(input.Sources) > 32 {
		writeError(w, 400, "invalid_source")
		return false
	}
	seen := make(map[string]bool)
	seenIDs := map[int64]bool{}
	for _, source := range input.Sources {
		if source.ID < 0 || source.ID > 0 && (seenIDs[source.ID] || source.Revision < 1) || len(source.DisplayPath) > 2048 || strings.ContainsAny(source.DisplayPath, "\x00\r\n") {
			writeError(w, 400, "invalid_source")
			return false
		}
		seenIDs[source.ID] = source.ID > 0
		key := source.Kind + "\x00" + source.Root
		if seen[key] || source.Name != "" && !validLabel(source.Name) {
			writeError(w, 400, "invalid_source")
			return false
		}
		seen[key] = true
		switch source.Kind {
		case "local":
			if !validSourcePath(source.Root) {
				writeError(w, 400, "invalid_source")
				return false
			}
			root, err := api.root.OpenRoot(source.Root)
			if err != nil {
				writeError(w, 400, "source_directory_unavailable")
				return false
			}
			root.Close()
		case "google_drive":
			if len(source.Root) > 200 || source.Root != "" && !googleFileIDPattern.MatchString(source.Root) {
				writeError(w, 400, "invalid_source")
				return false
			}
			drive := api.integrationSnapshot().drive
			if drive == nil || !drive.enabled() {
				writeError(w, 409, "google_drive_not_configured")
				return false
			}
		default:
			writeError(w, 400, "invalid_source")
			return false
		}
	}
	return true
}

func (api *mediaAPI) writeLibrary(w http.ResponseWriter, r *http.Request, user mediaUser, editing bool) {
	var input libraryEditorInput
	if !decodeLibraryEditor(w, r, &input) {
		return
	}
	if !validLabel(input.Name) || (!editing || input.MediaType != "") && !validMediaType(input.MediaType) || editing && (input.Revision < 1 || input.Enabled == nil || input.Source != nil) {
		writeError(w, 400, "invalid_library")
		return
	}
	cover, valid := parseLibraryCover(input)
	if !valid {
		writeError(w, 400, "invalid_library_cover")
		return
	}
	if (!editing || input.Sources != nil) && !api.validateLibrarySources(w, &input) {
		return
	}
	if !editing {
		for _, source := range input.Sources {
			if source.ID != 0 || source.Revision != 0 {
				writeError(w, 400, "invalid_source")
				return
			}
		}
	}
	var id int64
	if editing {
		var ok bool
		id, ok = requestID(w, r)
		if !ok {
			return
		}
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if editing && input.Sources != nil {
		var check int64
		err := api.db.QueryRow(ctx, `SELECT revision FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND revision=$3 AND kind='physical'`, api.serverID, id, input.Revision).Scan(&check)
		if catalogError(w, err) || catalogError(w, api.cancelLibraryJobs(ctx, id)) {
			return
		}
	}
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	action := "library_created"
	if editing {
		action = "library_configured"
		_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", -api.serverID)
		if err == nil {
			err = tx.QueryRow(ctx, `UPDATE panelio_media.libraries SET name=$3,enabled=$4,
			media_type=coalesce(nullif($6,''),media_type),revision=revision+1,
			cover_url=CASE WHEN $7 THEN $8 ELSE cover_url END,
			cover_content=CASE WHEN $7 THEN $9 ELSE cover_content END,
			cover_type=CASE WHEN $7 THEN $10 ELSE cover_type END
			WHERE server_id=$1 AND id=$2 AND revision=$5 RETURNING id`, api.serverID, id, input.Name, enabled, input.Revision, input.MediaType, cover.changed, cover.url, cover.content, cover.mime).Scan(&id)
		}
		if err == nil && input.Sources != nil {
			err = api.replaceLibrarySources(ctx, tx, id, input.Sources)
		}
		if err == nil {
			err = refreshAvailability(ctx, tx, api.serverID)
		}
	} else {
		err = tx.QueryRow(ctx, `INSERT INTO panelio_media.libraries(server_id,library_key,name,media_type,enabled,cover_url,cover_content,cover_type)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, api.serverID, randomID(), input.Name, input.MediaType, enabled, cover.url, cover.content, cover.mime).Scan(&id)
		for index, source := range input.Sources {
			if err != nil {
				break
			}
			name := source.Name
			if name == "" {
				prefix := []rune(input.Name)
				for len(string(prefix)) > 110 {
					prefix = prefix[:len(prefix)-1]
				}
				name = string(prefix) + "目录"
				if len(input.Sources) > 1 {
					name += " " + strconv.Itoa(index+1)
				}
			}
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path,display_path) VALUES($1,$2,$3,$4,$5,$6,$7)`, api.serverID, id, randomID(), name, source.Kind, source.Root, source.DisplayPath)
		}
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, action)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if catalogError(w, err) {
		return
	}
	if editing {
		w.WriteHeader(http.StatusNoContent)
	} else {
		rows, e := api.db.Query(ctx, `SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 ORDER BY id`, api.serverID, id)
		if catalogError(w, e) {
			return
		}
		ids, e := pgx.CollectRows(rows, pgx.RowTo[int64])
		if !catalogError(w, e) {
			writeJSON(w, http.StatusCreated, map[string]any{"id": id, "source_ids": ids, "revision": 1})
		}
	}
}

func (api *mediaAPI) libraryCover(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var content []byte
	var mime, address string
	err := api.db.QueryRow(ctx, `SELECT cover_content,cover_type,cover_url FROM panelio_media.libraries WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&content, &mime, &address)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(content) == 0 && address == "" {
		writeError(w, http.StatusNotFound, "library_cover_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	if address != "" {
		// Browser-only navigation to the administrator's image URL. The server
		// never fetches arbitrary hosts while processing a library cover.
		http.Redirect(w, r, address, http.StatusFound)
		return
	}
	hash := sha256.Sum256(content)
	etag := `"` + hex.EncodeToString(hash[:]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}
