package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

//go:embed web/*
var webFiles embed.FS

type mediaAPI struct {
	webListen           string
	playbackListen      string
	playbackBaseListen  string
	cacheRoot           string
	cacheMu             sync.Mutex
	cacheFetch          singleflight.Group
	cacheHits           atomic.Int64
	cacheMisses         atomic.Int64
	imageHTTP           *http.Client
	virtualHTTP         *http.Client
	probeCommand        string
	cacheSwept          time.Time
	db                  *pgxpool.Pool
	root                *os.Root
	serverID            int64
	secureCookies       bool
	loginSlots          chan struct{}
	loginMu             sync.Mutex
	loginAttempts       map[string]loginWindow
	dummyHash           []byte
	redis               *redis.Client
	lineKey             string
	nodeKey             string
	startedAt           time.Time
	nodeName            string
	trustedProxies      []netip.Prefix
	googleNetwork       *googleNetwork
	tmdb                *tmdbClient
	publicURL           string
	integrations        integrationConfig
	drive               *driveClient
	qb                  *qbClient
	telegram            *telegramClient
	transferRoot        *os.Root
	qbRoot              *os.Root
	organizedRoot       *os.Root
	transferCrypt       []byte
	integrationRuntime  atomic.Pointer[integrationRuntime]
	integrationMu       sync.Mutex
	integrationDefaults *integrationConfig
}

type mediaUser struct {
	ID            int64  `json:"id"`
	ServerID      int64  `json:"server_id"`
	Username      string `json:"username"`
	IsAdmin       bool   `json:"is_admin"`
	AllowDownload bool   `json:"-"`
}

type mediaItem struct {
	ID         int64     `json:"id"`
	ServerID   int64     `json:"server_id"`
	Title      string    `json:"title"`
	SizeBytes  int64     `json:"size_bytes"`
	ModifiedAt time.Time `json:"modified_at"`
}

func (api *mediaAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/admin/playback/status", api.protect(true, api.cacheStatus))
	mux.HandleFunc("DELETE /api/v1/admin/playback/cache/{kind}", api.protect(true, api.clearPlaybackCache))
	mux.HandleFunc("GET /api/v1/images/tmdb/{size}/{name}", api.protect(false, api.tmdbImage))
	mux.HandleFunc("GET /api/v1/admin/items/{id}/probe", api.protect(true, api.probeStatus))
	mux.HandleFunc("POST /api/v1/admin/items/{id}/probe", api.protect(true, api.requestProbe))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := databaseContext(r.Context())
		defer cancel()
		if err := api.ready(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "database_unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("POST /api/v1/auth/login", api.login)
	mux.HandleFunc("DELETE /api/v1/auth/session", api.protect(false, api.logout))
	mux.HandleFunc("GET /api/v1/me", api.protect(false, func(w http.ResponseWriter, r *http.Request, user mediaUser) {
		writeJSON(w, http.StatusOK, user)
	}))
	mux.HandleFunc("GET /api/v1/items", api.protect(false, api.listItems))
	mux.HandleFunc("GET /api/v1/items/{id}", api.protect(false, api.itemDetails))
	mux.HandleFunc("GET /api/v1/items/{id}/stream", api.protect(false, api.stream))
	mux.HandleFunc("GET /api/v1/items/{id}/progress", api.protect(false, api.getProgress))
	mux.HandleFunc("PUT /api/v1/items/{id}/progress", api.protect(false, api.saveProgress))
	mux.HandleFunc("GET /api/v1/admin/stats", api.protect(true, api.adminStats))
	api.registerCatalogRoutes(mux)
	api.registerIntegrationRoutes(mux)
	api.registerModuleRoutes(mux)
	api.registerFileOperationRoutes(mux)
	api.registerUserManagementRoutes(mux)
	api.registerPlaybackEntryRoutes(mux)
	api.registerEmbyRoutes(mux)
	api.registerNotificationRoutes(mux)
	mux.HandleFunc("GET /api/v1/admin/users", api.protect(true, api.adminUsers))
	mux.HandleFunc("PATCH /api/v1/admin/users/{id}", api.protect(true, api.updateUser))
	mux.HandleFunc("GET /api/v1/admin/scans", api.protect(true, api.listScans))
	mux.HandleFunc("POST /api/v1/admin/scans", api.protect(true, api.enqueueScan))
	mux.HandleFunc("GET /api/v1/admin/dashboard", api.protect(true, api.dashboard))
	mux.HandleFunc("GET /api/v1/admin/reports", api.protect(true, api.playbackReports))
	mux.HandleFunc("GET /api/v1/admin/events", api.protect(true, api.listHTTPEvents))
	mux.HandleFunc("GET /api/v1/admin/audit", api.protect(true, api.listAuditEvents))
	mux.HandleFunc("GET /api/v1/admin/google/network", api.protect(true, api.googleNetworkStatus))
	mux.HandleFunc("POST /api/v1/admin/google/network/probe", api.protect(true, api.probeGoogleNetwork))
	mux.HandleFunc("GET /api/v1/admin/tasks", api.protect(true, api.listTasks))
	mux.HandleFunc("PATCH /api/v1/admin/tasks/{id}", api.protect(true, api.configureTask))
	mux.HandleFunc("POST /api/v1/admin/tasks/{id}/run", api.protect(true, api.triggerTask))
	mux.HandleFunc("GET /api/v1/admin/tasks/{id}/runs", api.protect(true, api.listTaskRuns))
	mux.HandleFunc("GET /api/v1/admin/task-runs", api.protect(true, api.listTaskRuns))
	assets, _ := fs.Sub(webFiles, "web")
	mux.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServer(http.FS(assets))))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusTemporaryRedirect)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		imageSources := "'self' data: blob: https://image.tmdb.org"
		if strings.HasPrefix(r.URL.Path, "/admin/") {
			imageSources = "'self' data: blob: https:"
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src "+imageSources+"; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		api.observeHTTP(api.identifyEntry(normalizeEmbyRequests(mux))).ServeHTTP(w, r)
	})
}

func databaseContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, 5*time.Second)
}

func (api *mediaAPI) ready(ctx context.Context) error {
	var ready bool
	err := api.db.QueryRow(ctx, `SELECT version = $2 AND EXISTS (
		SELECT 1 FROM panelio_media.servers WHERE id = $1)
		FROM panelio_media.schema_version`, api.serverID, mediaSchemaVersion).Scan(&ready)
	if err == nil && !ready {
		return errors.New("schema or server is unavailable")
	}
	if err == nil && api.redis != nil {
		cacheCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		err = api.redis.Ping(cacheCtx).Err()
	}
	return err
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	return decodeJSONLimit(w, r, value, 4096)
}
func decodeJSONLimit(w http.ResponseWriter, r *http.Request, value any, limit int64) bool {
	if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "json_required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	reader := json.NewDecoder(r.Body)
	reader.DisallowUnknownFields()
	if err := reader.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return false
	}
	if err := reader.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return false
	}
	return true
}

func requestID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found")
		return 0, false
	}
	return id, true
}

func pageParameters(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	limit, offset := 30, 0
	var err error
	if text := r.URL.Query().Get("limit"); text != "" {
		limit, err = strconv.Atoi(text)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit")
			return 0, 0, false
		}
	}
	if text := r.URL.Query().Get("offset"); text != "" {
		offset, err = strconv.Atoi(text)
		if err != nil || offset < 0 || offset > 1000000 {
			writeError(w, http.StatusBadRequest, "invalid_offset")
			return 0, 0, false
		}
	}
	return limit, offset, true
}

func (api *mediaAPI) listItems(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	search := r.URL.Query().Get("q")
	libraryID, valid := optionalPositiveID(r.URL.Query().Get("library_id"))
	if !valid {
		writeError(w, 400, "invalid_library")
		return
	}
	if len(search) > 200 {
		writeError(w, http.StatusBadRequest, "invalid_search")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	// strpos treats user text literally, including percent and underscore.
	rows, err := api.db.Query(ctx, `SELECT id, server_id, title, size_bytes, modified_at
		FROM panelio_media.items WHERE server_id = $1 AND available
		AND ($2 = '' OR strpos(lower(title), lower($2)) > 0)
		AND ($5=0 OR EXISTS(SELECT 1 FROM panelio_media.source_entries e
		 JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
		 JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
		 WHERE e.server_id=items.server_id AND e.item_id=items.id AND l.id=$5 AND s.enabled AND l.enabled))
		ORDER BY id LIMIT $3 OFFSET $4`, api.serverID, search, limit, offset, libraryID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	items := make([]mediaItem, 0)
	for rows.Next() {
		var item mediaItem
		if err := rows.Scan(&item.ID, &item.ServerID, &item.Title, &item.SizeBytes, &item.ModifiedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "catalog_read_failed")
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "limit": limit, "offset": offset})
}

func (api *mediaAPI) findItem(ctx context.Context, id int64) (mediaItem, string, error) {
	var item mediaItem
	var relativePath string
	err := api.db.QueryRow(ctx, `SELECT id, server_id, title, size_bytes, modified_at, relative_path
		FROM panelio_media.items WHERE server_id = $1 AND id = $2 AND available`,
		api.serverID, id).Scan(&item.ID, &item.ServerID, &item.Title, &item.SizeBytes, &item.ModifiedAt, &relativePath)
	return item, relativePath, err
}

func itemError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "item_not_found")
		return true
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return true
	}
	return false
}

func (api *mediaAPI) itemDetails(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	item, _, err := api.findItem(ctx, id)
	if itemError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (api *mediaAPI) stream(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.allowMediaRequest(w, r, user) {
		return
	}
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	_, relativePath, err := api.findItem(ctx, id)
	cancel()
	if itemError(w, err) {
		return
	}
	if strings.HasPrefix(relativePath, "/@drive/") {
		api.streamDriveItem(w, r, user, id)
		return
	}
	api.autoProbe(r.Context(), id)
	file, err := api.root.Open(relativePath)
	if err != nil {
		writeError(w, http.StatusNotFound, "media_unavailable")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "media_unavailable")
		return
	}
	contentType := mediaContentTypes[strings.ToLower(path.Ext(relativePath))]
	if contentType == "" {
		writeError(w, http.StatusNotFound, "media_unavailable")
		return
	}
	w.Header().Set("Content-Type", contentType)
	stop, err := api.beginStream(r, user, id)
	if err != nil {
		if errors.Is(err, errStreamLimit) {
			w.Header().Set("Retry-After", "10")
			writeError(w, 429, "stream_concurrency_limited")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "traffic_recording_unavailable")
		return
	}
	defer stop()
	http.ServeContent(w, r, "", info.ModTime(), file)
}
