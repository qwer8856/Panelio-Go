package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

type verifiedLineKey struct{}

func (api *mediaAPI) requestLine(r *http.Request) string {
	if value, ok := r.Context().Value(verifiedLineKey{}).(string); ok {
		return value
	}
	if trace := requestObservation(r); trace != nil && trace.LineKey != "" {
		return trace.LineKey
	}
	return api.lineKey
}
func (api *mediaAPI) identifyEntry(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := r.Header.Get("X-Panelio-Entry-Token")
		if value == "" {
			next.ServeHTTP(w, r)
			return
		}
		if len(value) > 128 {
			writeError(w, 403, "entry_authentication_failed")
			return
		}
		hash := sha256.Sum256([]byte(value))
		ctx, cancel := databaseContext(r.Context())
		defer cancel()
		var key string
		err := api.db.QueryRow(ctx, `SELECT line_key FROM panelio_media.playback_entries WHERE server_id=$1 AND token_hash=$2 AND enabled AND purpose='entry' AND deleted_at IS NULL`, api.serverID, hash[:]).Scan(&key)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 403, "entry_authentication_failed")
			return
		}
		if err != nil {
			writeError(w, 503, "entry_authentication_unavailable")
			return
		}
		if trace := requestObservation(r); trace != nil {
			trace.LineKey = key
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), verifiedLineKey{}, key)))
	})
}

type entryInput struct {
	Name     string `json:"name"`
	Scheme   string `json:"scheme"`
	Host     string `json:"host"`
	Port     string `json:"port"`
	Path     string `json:"path"`
	Purpose  string `json:"purpose"`
	Note     string `json:"note"`
	Enabled  bool   `json:"enabled"`
	Revision *int64 `json:"revision"`
}

func entryBaseURL(input entryInput) (string, error) {
	host := strings.TrimSpace(input.Host)
	if len(host) > 512 || strings.ContainsAny(host, "\r\n\\?#@") || strings.Contains(host, "://") {
		return "", errors.New("invalid entry host")
	}
	if !allowedFilter(input.Scheme, "http", "https") {
		return "", errors.New("invalid entry scheme")
	}
	parsed, err := url.Parse(input.Scheme + "://" + host)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil {
		return "", errors.New("invalid entry host")
	}
	if input.Port != "" {
		port, err := strconv.Atoi(input.Port)
		if err != nil || port < 1 || port > 65535 || parsed.Port() != "" {
			return "", errors.New("invalid entry port")
		}
		parsed.Host = parsed.Host + ":" + strconv.Itoa(port)
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("invalid entry port")
		}
	}
	if input.Path != "" {
		if parsed.Path != "" && parsed.Path != "/" {
			return "", errors.New("entry path specified twice")
		}
		path, decodeErr := url.PathUnescape(input.Path)
		if decodeErr != nil {
			return "", errors.New("invalid entry path")
		}
		parsed.Path = path
	}
	if parsed.Path != "" && (!strings.HasPrefix(parsed.Path, "/") || strings.ContainsAny(parsed.Path, "\\?#") || strings.ContainsFunc(parsed.Path, unicode.IsControl) || strings.Contains(parsed.Path, "..")) {
		return "", errors.New("invalid entry path")
	}
	if !validLabel(input.Name) || len(input.Note) > 2000 || strings.ContainsRune(input.Note, 0) || !allowedFilter(input.Purpose, "entry", "play_egress") {
		return "", errors.New("invalid entry profile")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}
func (api *mediaAPI) registerPlaybackEntryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/entries", api.protect(true, api.listPlaybackEntries))
	mux.HandleFunc("POST /api/v1/admin/entries", api.protect(true, api.savePlaybackEntry))
	mux.HandleFunc("PUT /api/v1/admin/entries/{id}", api.protect(true, api.savePlaybackEntry))
	mux.HandleFunc("POST /api/v1/admin/entries/{id}/check", api.protect(true, api.checkPlaybackEntry))
	mux.HandleFunc("GET /api/v1/admin/entries/{id}/proxy", api.protect(true, api.playbackProxyConfig))
	mux.HandleFunc("DELETE /api/v1/admin/entries/{id}", api.protect(true, api.deletePlaybackEntry))
	mux.HandleFunc("GET /api/v1/me/lines", api.protect(false, api.availableUserLines))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
}

const entryViewSQL = `SELECT id,line_key,name,base_url,purpose,enabled,note,revision,health,last_checked_at,last_success_at,created_at FROM panelio_media.playback_entries WHERE server_id=$1 AND deleted_at IS NULL`

func (api *mediaAPI) listPlaybackEntries(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, entryViewSQL+` ORDER BY id`, api.serverID)
	if catalogError(w, err) {
		return
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		preferences := nodePreferences{Name: api.nodeName}
		revision, readErr := api.readModule(ctx, "nodes", &preferences)
		if catalogError(w, readErr) {
			return
		}
		writeJSON(w, 200, map[string]any{"entries": entries, "builtin_line": api.lineKey, "current_node_key": api.nodeKey, "node_profile": savedModule{revision, preferences}, "listen": api.playbackListen, "web_listen": api.webListen, "encryption_available": len(api.integrationSnapshot().transferKey) == 32})
	}
}
func (api *mediaAPI) savePlaybackEntry(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input entryInput
	if !decodeJSON(w, r, &input) {
		return
	}
	base, err := entryBaseURL(input)
	if err != nil {
		writeError(w, 400, "invalid_entry_profile")
		return
	}
	id := int64(0)
	creating := r.Method == "POST"
	if !creating {
		var ok bool
		id, ok = requestID(w, r)
		if !ok {
			return
		}
		if input.Revision == nil {
			writeError(w, 400, "entry_revision_required")
			return
		}
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	action := "entry_configured"
	revision := int64(1)
	if creating {
		key := api.integrationSnapshot().transferKey
		if len(key) != 32 {
			writeError(w, 409, "storage_config_key_required")
			return
		}
		// Serialize creation so concurrent requests cannot exceed the per-server limit.
		if _, err = tx.Exec(ctx, `SELECT id FROM panelio_media.servers WHERE id=$1 FOR UPDATE`, api.serverID); catalogError(w, err) {
			return
		}
		var count int
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM panelio_media.playback_entries WHERE server_id=$1 AND deleted_at IS NULL`, api.serverID).Scan(&count); catalogError(w, err) {
			return
		}
		if count >= 100 {
			writeError(w, 409, "entry_limit_reached")
			return
		}
		line := "entry-" + randomID()[:16]
		token := randomID() + randomID()
		hash := sha256.Sum256([]byte(token))
		encrypted, encErr := encryptIntegrationConfig(key, []byte(token), fmt.Sprintf("%d:entry:%s", api.serverID, line))
		if catalogError(w, encErr) {
			return
		}
		err = tx.QueryRow(ctx, `INSERT INTO panelio_media.playback_entries(server_id,line_key,name,base_url,purpose,enabled,note,token_hash,encrypted_token,created_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, api.serverID, line, input.Name, base, input.Purpose, input.Enabled, input.Note, hash[:], encrypted, user.ID).Scan(&id)
		action = "entry_created"
	} else {
		var existingBase string
		var existingPurpose string
		err = tx.QueryRow(ctx, `SELECT revision,base_url,purpose FROM panelio_media.playback_entries WHERE server_id=$1 AND id=$2 AND deleted_at IS NULL FOR UPDATE`, api.serverID, id).Scan(&revision, &existingBase, &existingPurpose)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "entry_not_found")
			return
		}
		if catalogError(w, err) {
			return
		}
		if revision != *input.Revision {
			writeError(w, 409, "entry_profile_conflict")
			return
		}
		_, err = tx.Exec(ctx, `UPDATE panelio_media.playback_entries SET name=$3,base_url=$4,purpose=$5,enabled=$6,note=$7,revision=revision+1,
  health=CASE WHEN base_url<>$4 THEN 'unknown' ELSE health END,last_checked_at=CASE WHEN base_url<>$4 THEN NULL ELSE last_checked_at END WHERE server_id=$1 AND id=$2`, api.serverID, id, input.Name, base, input.Purpose, input.Enabled, input.Note)
		revision++
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, action)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		status := 200
		if creating {
			status = 201
		}
		writeJSON(w, status, map[string]any{"id": id, "revision": revision})
	}
}
func (api *mediaAPI) checkPlaybackEntry(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	var base string
	var revision int64
	err := api.db.QueryRow(ctx, `SELECT base_url,revision FROM panelio_media.playback_entries WHERE server_id=$1 AND id=$2 AND deleted_at IS NULL`, api.serverID, id).Scan(&base, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "entry_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/health", nil)
	if err != nil {
		writeError(w, 400, "invalid_entry_profile")
		return
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	healthy := false
	if err == nil {
		defer response.Body.Close()
		var result struct {
			Status string `json:"status"`
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, 1025))
		healthy = readErr == nil && len(data) <= 1024 && response.StatusCode == 200 && json.Unmarshal(data, &result) == nil && allowedFilter(result.Status, "ok", "ready", "healthy")
	}
	state := "unreachable"
	if healthy {
		state = "healthy"
	}
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.playback_entries SET health=$3,last_checked_at=clock_timestamp(),last_success_at=CASE WHEN $3='healthy' THEN clock_timestamp() ELSE last_success_at END WHERE server_id=$1 AND id=$2 AND revision=$4 AND deleted_at IS NULL`, api.serverID, id, state, revision)
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 409, "entry_profile_conflict")
		return
	}
	writeJSON(w, 200, map[string]any{"healthy": healthy, "health": state})
}
func (api *mediaAPI) playbackProxyConfig(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var line, purpose string
	var encrypted []byte
	err := api.db.QueryRow(ctx, `SELECT line_key,purpose,encrypted_token FROM panelio_media.playback_entries WHERE server_id=$1 AND id=$2 AND deleted_at IS NULL`, api.serverID, id).Scan(&line, &purpose, &encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "entry_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	if purpose != "entry" {
		writeError(w, 409, "entry_egress_not_supported")
		return
	}
	token, err := decryptIntegrationConfig(api.integrationSnapshot().transferKey, encrypted, fmt.Sprintf("%d:entry:%s", api.serverID, line))
	if catalogError(w, err) {
		return
	}
	text := "# 播放域名的 location 配置；网页管理使用另一个域名转发到 8097。\n# host 网络的同机反代可将 panelio-go 替换为 127.0.0.1。\n# 如使用路径前缀，location 和 proxy_pass 均以 / 结尾，以移除入口前缀。\nproxy_pass " + api.playbackUpstream(ctx) + ";\nproxy_http_version 1.1;\nproxy_set_header Host $host;\nproxy_set_header X-Panelio-Entry-Token " + string(token) + ";\nproxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\nproxy_set_header X-Forwarded-Proto $scheme;\nproxy_set_header X-Forwarded-Port $server_port;\nproxy_buffering off;\nproxy_read_timeout 3600s;\n"
	if err = catalogAuditExec(ctx, api, user.ID, id, "entry_config_viewed"); catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]string{"line_key": line, "config": text})
}
func catalogAuditExec(ctx context.Context, api *mediaAPI, actor, id int64, action string) error {
	_, err := api.db.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,$3,$4)`, api.serverID, actor, action, id)
	return err
}
func (api *mediaAPI) deletePlaybackEntry(w http.ResponseWriter, r *http.Request, user mediaUser) {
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
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE panelio_media.playback_entries SET enabled=false,deleted_at=clock_timestamp(),revision=revision+1 WHERE server_id=$1 AND id=$2 AND revision=$3 AND deleted_at IS NULL`, api.serverID, id, input.Revision)
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 409, "entry_profile_conflict")
		return
	}
	if err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "entry_deleted"); err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}
func (api *mediaAPI) availableUserLines(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var policy string
	var lines []string
	if err := api.db.QueryRow(ctx, `SELECT line_policy,allowed_lines FROM panelio_media.users WHERE server_id=$1 AND id=$2`, api.serverID, user.ID).Scan(&policy, &lines); catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT line_key,name,base_url,health FROM panelio_media.playback_entries WHERE server_id=$1 AND enabled AND deleted_at IS NULL AND purpose='entry' AND ($2='all' OR ($2='selected' AND line_key=ANY($3::text[]))) ORDER BY id`, api.serverID, policy, lines)
	if catalogError(w, err) {
		return
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	config := accessSettings{}
	if _, err = api.readModule(ctx, "access", &config); catalogError(w, err) {
		return
	}
	globalAllowed := func(line string) bool {
		return user.IsAdmin || len(config.AllowedLines) == 0 || allowedFilter(line, config.AllowedLines...)
	}
	filtered := []map[string]any{}
	for _, entry := range entries {
		if globalAllowed(entry["line_key"].(string)) {
			filtered = append(filtered, entry)
		}
	}
	if (policy == "all" || (policy == "selected" && allowedFilter(api.lineKey, lines...))) && globalAllowed(api.lineKey) {
		if public := api.playbackPublicAddress(ctx); public != "" {
			filtered = append([]map[string]any{{"line_key": api.lineKey, "name": api.nodeName, "base_url": public, "health": "healthy"}}, filtered...)
		}
	}
	writeJSON(w, 200, map[string]any{"lines": filtered})
}
