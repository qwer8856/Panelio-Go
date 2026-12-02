package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type systemSettings struct {
	Brand     string `json:"brand"`
	PublicURL string `json:"public_url"`
	LogDays   int    `json:"log_days"`
}
type accessSettings struct {
	BlockedClients  []string `json:"blocked_clients"`
	AllowedLines    []string `json:"allowed_lines"`
	BlockedNetworks []string `json:"blocked_networks"`
	RequireRange    bool     `json:"require_range"`
	MaxConcurrent   int      `json:"max_concurrent"`
}
type savedModule struct {
	Revision int64 `json:"revision"`
	Data     any   `json:"data"`
}

type nodePreferences struct {
	Name string `json:"name"`
}

func (api *mediaAPI) readModule(ctx context.Context, module string, value any) (int64, error) {
	var revision int64
	var data []byte
	err := api.db.QueryRow(ctx, `SELECT revision,data FROM panelio_media.module_settings WHERE server_id=$1 AND module=$2`, api.serverID, module).Scan(&revision, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return revision, json.Unmarshal(data, value)
}
func (api *mediaAPI) systemConfig(ctx context.Context) (systemSettings, int64, error) {
	config := systemSettings{Brand: "Panelio", PublicURL: api.publicURL, LogDays: 30}
	revision, err := api.readModule(ctx, "system", &config)
	return config, revision, err
}
func (api *mediaAPI) publicAddress(ctx context.Context) string {
	config, _, err := api.systemConfig(ctx)
	if err != nil {
		return ""
	}
	return config.PublicURL
}
func (api *mediaAPI) registerModuleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/settings/{module}", api.protect(true, api.getModuleSettings))
	mux.HandleFunc("PUT /api/v1/admin/settings/{module}", api.protect(true, api.saveModuleSettings))
	mux.HandleFunc("GET /api/v1/admin/logs", api.protect(true, api.listSystemLogs))
	mux.HandleFunc("POST /api/v1/admin/logs/cleanup", api.protect(true, api.cleanupSystemLogs))
	mux.HandleFunc("POST /api/v1/admin/storage/access/tmdb/check", api.protect(true, api.checkTMDB))
	mux.HandleFunc("POST /api/v1/admin/storage/access/telegram/check", api.protect(true, api.checkTelegram))
	mux.HandleFunc("POST /api/v1/admin/storage/access/tvdb/check", api.protect(true, api.checkExternalMetadata))
	mux.HandleFunc("POST /api/v1/admin/storage/access/douban/check", api.protect(true, api.checkExternalMetadata))
	api.registerMediaToolsRoutes(mux)
}
func (api *mediaAPI) getModuleSettings(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	switch r.PathValue("module") {
	case "system":
		config, revision, err := api.systemConfig(ctx)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	case "access":
		config := accessSettings{BlockedClients: []string{}, AllowedLines: []string{}, BlockedNetworks: []string{}}
		revision, err := api.readModule(ctx, "access", &config)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	case "nodes":
		config := nodePreferences{Name: api.nodeName}
		revision, err := api.readModule(ctx, "nodes", &config)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	case "scraping":
		config, revision, err := api.scrapingConfig(ctx)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	case "playback":
		config, revision, err := api.playbackConfig(ctx)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	case "upload":
		config, revision, err := api.organizedConfig(ctx)
		if !catalogError(w, err) {
			writeJSON(w, 200, savedModule{revision, config})
		}
	default:
		writeError(w, 404, "module_not_found")
	}
}
func validAccessSettings(config accessSettings) bool {
	if config.MaxConcurrent < 0 || config.MaxConcurrent > 100 || len(config.BlockedClients) > 50 || len(config.AllowedLines) > 50 || len(config.BlockedNetworks) > 50 {
		return false
	}
	for _, client := range config.BlockedClients {
		if !validLabel(client) {
			return false
		}
	}
	for _, line := range config.AllowedLines {
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(line) {
			return false
		}
	}
	for _, network := range config.BlockedNetworks {
		if _, err := netip.ParsePrefix(network); err != nil {
			return false
		}
	}
	return true
}
func (api *mediaAPI) saveModuleSettings(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Revision *int64          `json:"revision"`
		Data     json.RawMessage `json:"data"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Revision == nil || *input.Revision < 0 {
		writeError(w, 400, "invalid_module_config")
		return
	}
	module := r.PathValue("module")
	var value any
	switch module {
	case "system":
		value = &systemSettings{}
	case "access":
		value = &accessSettings{}
	case "nodes":
		value = &nodePreferences{}
	case "scraping":
		value = &scrapingSettings{Concurrency: 1}
	case "playback":
		config := defaultPlaybackSettings()
		value = &config
	case "upload":
		value = &organizedSettings{}
	default:
		writeError(w, 404, "module_not_found")
		return
	}
	decoder := json.NewDecoder(strings.NewReader(string(input.Data)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil {
		writeError(w, 400, "invalid_module_config")
		return
	}
	switch config := value.(type) {
	case *playbackSettings:
		if !validPlaybackSettings(*config) {
			writeError(w, 400, "invalid_playback_settings")
			return
		}
		address, err := playbackAddress(api.playbackBaseListen, config.ListenPort)
		if err != nil || (api.webListen != "" && listenPort(address) == listenPort(api.webListen)) {
			writeError(w, 400, "playback_port_conflicts_with_web")
			return
		}
		config.PublicURL = strings.TrimRight(config.PublicURL, "/")
		for _, kind := range []string{"vfs", "images"} {
			if (kind == "vfs" && config.VFSEnabled) || (kind == "images" && config.ImageEnabled) {
				if err := api.cacheWritable(kind); err != nil {
					writeError(w, 409, "cache_directory_unavailable")
					return
				}
			}
		}

	case *systemSettings:
		public, err := parsePublicURL(config.PublicURL)
		if err != nil || !validLabel(config.Brand) || config.LogDays < 1 || config.LogDays > 365 {
			writeError(w, 400, "invalid_module_config")
			return
		}
		config.PublicURL = public
	case *accessSettings:
		if !validAccessSettings(*config) {
			writeError(w, 400, "invalid_module_config")
			return
		}
	case *nodePreferences:
		if !validLabel(config.Name) {
			writeError(w, 400, "invalid_module_config")
			return
		}
	case *scrapingSettings:
		if !validMetadataProviders(config.Providers) || !validScrapeConcurrency(config.Concurrency) {
			writeError(w, 400, "invalid_module_config")
			return
		}
	case *organizedSettings:
		if !validOrganizedSettings(*config) {
			writeError(w, 400, "invalid_upload_settings")
			return
		}
		if config.Enabled && !api.organizedReady(w) {
			return
		}
	}
	data, _ := json.Marshal(value)
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	// The server row also serializes the first insert when there is no settings row yet.
	var server int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.servers WHERE id=$1 FOR UPDATE`, api.serverID).Scan(&server)
	var revision int64
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.module_settings WHERE server_id=$1 AND module=$2`, api.serverID, module).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		}
	}
	if catalogError(w, err) {
		return
	}
	if revision != *input.Revision {
		writeError(w, 409, "module_config_conflict")
		return
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.module_settings(server_id,module,data,updated_by) VALUES($1,$2,$3,$4)
 ON CONFLICT(server_id,module) DO UPDATE SET data=EXCLUDED.data,updated_by=EXCLUDED.updated_by,updated_at=clock_timestamp(),revision=module_settings.revision+1`, api.serverID, module, data, user.ID)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, api.serverID, "module_configured")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		api.recordSystemLog(r.Context(), "info", "configuration", "module_saved")
		writeJSON(w, 200, map[string]any{"saved": true, "revision": revision + 1})
	}
}

func (api *mediaAPI) allowMediaRequest(w http.ResponseWriter, r *http.Request, user mediaUser) bool {
	if user.IsAdmin {
		return true
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	config := accessSettings{}
	_, err := api.readModule(ctx, "access", &config)
	if err != nil {
		writeError(w, 503, "access_policy_unavailable")
		return false
	}
	blocked := false
	var linePolicy string
	var allowedLines []string
	if err := api.db.QueryRow(ctx, `SELECT line_policy,allowed_lines FROM panelio_media.users WHERE server_id=$1 AND id=$2`, api.serverID, user.ID).Scan(&linePolicy, &allowedLines); err != nil {
		writeError(w, 503, "access_policy_unavailable")
		return false
	}
	if linePolicy == "none" {
		blocked = true
	}
	if linePolicy == "selected" {
		allowed := false
		for _, line := range allowedLines {
			if line == api.requestLine(r) {
				allowed = true
			}
		}
		blocked = !allowed
	}
	client := strings.ToLower(r.UserAgent())
	for _, part := range config.BlockedClients {
		if strings.Contains(client, strings.ToLower(part)) {
			blocked = true
		}
	}
	if len(config.AllowedLines) > 0 {
		allowed := false
		for _, line := range config.AllowedLines {
			if api.requestLine(r) == line {
				allowed = true
			}
		}
		blocked = blocked || !allowed
	}
	host, _, _ := net.SplitHostPort(api.requestAddress(r))
	address, _ := netip.ParseAddr(host)
	for _, network := range config.BlockedNetworks {
		prefix, err := netip.ParsePrefix(network)
		if err == nil && prefix.Contains(address.Unmap()) {
			blocked = true
		}
	}
	if config.RequireRange && r.Method == http.MethodGet && r.Header.Get("Range") == "" {
		blocked = true
	}
	if blocked {
		writeError(w, 403, "media_access_denied")
		return false
	}
	return true
}

func (api *mediaAPI) checkTMDB(w http.ResponseWriter, r *http.Request, user mediaUser) {
	client := api.tmdbSnapshot()
	if client == nil || client.token == "" {
		writeJSON(w, 200, map[string]any{"configured": false, "connected": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var response map[string]any
	err := client.get(ctx, "/configuration", nil, &response)
	code := ""
	if err != nil {
		code = "tmdb_connection_failed"
		var provider *providerError
		if errors.As(err, &provider) {
			code = provider.Code
		}
	}
	writeJSON(w, 200, map[string]any{"configured": true, "connected": err == nil, "error": code, "api_url": client.baseURL})
}
func (api *mediaAPI) checkTelegram(w http.ResponseWriter, r *http.Request, user mediaUser) {
	client := api.integrationSnapshot().telegram
	if client == nil || !client.enabled() {
		writeJSON(w, 200, map[string]any{"configured": false, "connected": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	name, err := client.check(ctx)
	writeJSON(w, 200, map[string]any{"configured": true, "connected": err == nil, "bot_name": name})
}

// Callers supply fixed component/code identifiers, never upstream error text, URLs or credentials.
func (api *mediaAPI) recordSystemLog(parent context.Context, level, component, code string) {
	if api.db == nil {
		return
	}
	valid := regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,79}$`)
	if !valid.MatchString(component) || !valid.MatchString(code) {
		return
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	if _, err := api.db.Exec(ctx, `INSERT INTO panelio_media.system_logs(server_id,level,component,code) VALUES($1,$2,$3,$4)`, api.serverID, level, component, code); err == nil {
		api.recordAdminNotification(ctx, level, component, code)
	}
}
func (api *mediaAPI) listSystemLogs(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	level, component, q := r.URL.Query().Get("level"), r.URL.Query().Get("component"), r.URL.Query().Get("q")
	if len(q) > 128 || len(component) > 80 || (level != "" && level != "info" && level != "warning" && level != "error") {
		writeError(w, 400, "invalid_log_filter")
		return
	}
	var since *time.Time
	if text := r.URL.Query().Get("since"); text != "" {
		parsed, err := time.Parse(time.RFC3339, text)
		if err != nil {
			writeError(w, 400, "invalid_log_filter")
			return
		}
		since = &parsed
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT id,level,component,code,created_at FROM panelio_media.system_logs
 WHERE server_id=$1 AND ($2='' OR level=$2) AND ($3='' OR component=$3) AND ($4='' OR code ILIKE '%'||$4||'%')
 AND ($7::timestamptz IS NULL OR created_at >= $7) ORDER BY id DESC LIMIT $5 OFFSET $6`, api.serverID, level, component, q, limit, offset, since)
	if catalogError(w, err) {
		return
	}
	logs, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"logs": logs})
	}
}
func (api *mediaAPI) purgeSystemLogs(ctx context.Context) (int64, error) {
	config, _, err := api.systemConfig(ctx)
	if err != nil {
		return 0, err
	}
	result, err := api.db.Exec(ctx, `DELETE FROM panelio_media.system_logs WHERE server_id=$1 AND created_at<clock_timestamp()-$2*interval '1 day'`, api.serverID, config.LogDays)
	return result.RowsAffected(), err
}
func (api *mediaAPI) cleanupSystemLogs(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	count, err := api.purgeSystemLogs(ctx)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"removed": count})
	}
}
