package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type integrationRuntime struct {
	revision     int64
	config       integrationConfig
	drive        *driveClient
	qb           *qbClient
	telegram     *telegramClient
	tmdb         *tmdbClient
	tvdb, douban *externalMetadataClient
	transferRoot *os.Root
	qbRoot       *os.Root
	transferKey  []byte
}

type driveAccessConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
	FolderID     string `json:"folder_id"`
}

type qbAccessConfig struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type telegramAccessConfig struct {
	Token  string   `json:"token"`
	Secret string   `json:"secret"`
	Chats  []string `json:"chats"`
}

type tmdbAccessConfig struct {
	Token  string `json:"token"`
	APIURL string `json:"api_url,omitempty"`
}
type metadataAccessConfig struct {
	Token  string `json:"token"`
	PIN    string `json:"pin,omitempty"`
	APIURL string `json:"api_url"`
}

func (api *mediaAPI) tmdbSnapshot() *tmdbClient {
	if current := api.integrationRuntime.Load(); current != nil {
		return current.tmdb
	}
	return api.tmdb
}

func (api *mediaAPI) integrationSnapshot() integrationRuntime {
	if current := api.integrationRuntime.Load(); current != nil {
		return *current
	}
	return integrationRuntime{config: api.integrations, drive: api.drive, qb: api.qb, telegram: api.telegram, tmdb: api.tmdb,
		transferRoot: api.transferRoot, qbRoot: api.qbRoot, transferKey: api.transferCrypt}
}

func (api *mediaAPI) installIntegrationConfig(config integrationConfig) {
	api.publishIntegrationConfig(config, 0)
}

func (api *mediaAPI) publishIntegrationConfig(config integrationConfig, revision int64) {
	previous := api.integrationSnapshot()
	if api.integrationDefaults == nil {
		defaults := previous.config
		api.integrationDefaults = &defaults
	}
	drive, qb, telegram := previous.drive, previous.qb, previous.telegram
	if drive == nil || config.driveClientID != previous.config.driveClientID || config.driveClientSecret != previous.config.driveClientSecret || config.driveRefreshToken != previous.config.driveRefreshToken || config.driveFolderID != previous.config.driveFolderID {
		drive = newDriveClient(config)
	}
	if qb == nil || config.qbURL != previous.config.qbURL || config.qbUsername != previous.config.qbUsername || config.qbPassword != previous.config.qbPassword {
		qb = newQBClient(config)
	}
	if telegram == nil || config.telegramToken != previous.config.telegramToken || config.telegramWebhookSecret != previous.config.telegramWebhookSecret || strings.Join(config.telegramChats, ",") != strings.Join(previous.config.telegramChats, ",") {
		telegram = newTelegramClient(config)
	}
	tmdb := previous.tmdb
	if tmdb == nil || config.tmdbToken != previous.config.tmdbToken || config.tmdbURL != previous.config.tmdbURL {
		tmdb = newTMDBClient(config.tmdbToken)
		if config.tmdbURL != "" {
			tmdb.baseURL = normalizeTMDBAPIURL(config.tmdbURL)
		}
	}
	tvdb, douban := previous.tvdb, previous.douban
	if tvdb == nil || config.tvdbKey != previous.config.tvdbKey || config.tvdbPIN != previous.config.tvdbPIN || config.tvdbURL != previous.config.tvdbURL {
		tvdb = newExternalMetadataClient("tvdb", config.tvdbURL, config.tvdbKey, config.tvdbPIN)
	}
	if douban == nil || config.doubanToken != previous.config.doubanToken || config.doubanURL != previous.config.doubanURL {
		douban = newExternalMetadataClient("douban", config.doubanURL, config.doubanToken, "")
	}
	api.integrationRuntime.Store(&integrationRuntime{revision: revision,
		config: config, drive: drive, qb: qb, telegram: telegram, tmdb: tmdb, tvdb: tvdb, douban: douban,
		transferRoot: previous.transferRoot, qbRoot: previous.qbRoot, transferKey: append([]byte(nil), config.transferKey...),
	})
}

func (api *mediaAPI) refreshIntegrationConfig(ctx context.Context) error {
	api.integrationMu.Lock()
	defer api.integrationMu.Unlock()
	queryCtx, cancel := databaseContext(ctx)
	defer cancel()
	tx, err := api.db.Begin(queryCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(queryCtx)
	var revision int64
	if err = tx.QueryRow(queryCtx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR SHARE`, api.serverID).Scan(&revision); err != nil {
		return err
	}
	if revision == api.integrationSnapshot().revision {
		return nil
	}
	defaults := api.integrationSnapshot().config
	if api.integrationDefaults != nil {
		defaults = *api.integrationDefaults
	}
	config, err := loadRuntimeIntegrationConfig(queryCtx, tx, api.serverID, defaults)
	if err != nil {
		return err
	}
	if err = tx.Commit(queryCtx); err != nil {
		return err
	}
	api.publishIntegrationConfig(config, revision)
	return nil
}

func integrationConfigKey(master []byte) ([]byte, error) {
	if len(master) != 32 {
		return nil, errors.New("runtime integration encryption key is unavailable")
	}
	mac := hmac.New(sha256.New, master)
	_, _ = mac.Write([]byte("panelio-runtime-integration-config-v1"))
	return mac.Sum(nil), nil
}

func encryptIntegrationConfig(master, plaintext []byte, identity string) ([]byte, error) {
	key, err := integrationConfigKey(master)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("runtime integration encryption is unavailable")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("runtime integration encryption is unavailable")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, errors.New("runtime integration encryption is unavailable")
	}
	return append(nonce, aead.Seal(nil, nonce, plaintext, []byte("panelio-runtime-integration-config-v1:"+identity))...), nil
}

func decryptIntegrationConfig(master, ciphertext []byte, identity string) ([]byte, error) {
	key, err := integrationConfigKey(master)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("runtime integration decryption is unavailable")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil || len(ciphertext) < aead.NonceSize()+aead.Overhead() {
		return nil, errors.New("saved integration configuration is invalid")
	}
	plain, err := aead.Open(nil, ciphertext[:aead.NonceSize()], ciphertext[aead.NonceSize():], []byte("panelio-runtime-integration-config-v1:"+identity))
	if err != nil {
		return nil, errors.New("saved integration configuration could not be decrypted")
	}
	return plain, nil
}

func loadRuntimeIntegrationConfig(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, serverID int64, config integrationConfig) (integrationConfig, error) {
	defaultTMDBToken := config.tmdbToken
	queryCtx, cancel := databaseContext(ctx)
	defer cancel()
	rows, err := db.Query(queryCtx, `SELECT provider,enabled,encrypted_config FROM panelio_media.runtime_integrations WHERE server_id=$1`, serverID)
	if err != nil {
		return config, errors.New("could not load saved storage configuration")
	}
	defer rows.Close()
	for rows.Next() {
		var provider string
		var enabled bool
		var encrypted []byte
		if err = rows.Scan(&provider, &enabled, &encrypted); err != nil {
			return config, errors.New("could not read saved storage configuration")
		}
		var plain []byte
		if enabled {
			plain, err = decryptIntegrationConfig(config.transferKey, encrypted, fmt.Sprintf("%d:%s", serverID, provider))
			if err != nil {
				return config, err
			}
		}
		switch provider {
		case "google_drive":
			if !enabled {
				config.driveClientID, config.driveClientSecret, config.driveRefreshToken, config.driveFolderID = "", "", "", ""
				continue
			}
			var saved driveAccessConfig
			if json.Unmarshal(plain, &saved) != nil {
				return config, errors.New("saved Google Drive configuration is invalid")
			}
			config.driveClientID, config.driveClientSecret, config.driveRefreshToken, config.driveFolderID = saved.ClientID, saved.ClientSecret, saved.RefreshToken, saved.FolderID
		case "qbittorrent":
			if !enabled {
				config.qbURL, config.qbUsername, config.qbPassword = "", "", ""
				continue
			}
			var saved qbAccessConfig
			if json.Unmarshal(plain, &saved) != nil {
				return config, errors.New("saved qBittorrent configuration is invalid")
			}
			config.qbURL, config.qbUsername, config.qbPassword = saved.URL, saved.Username, saved.Password
		case "telegram":
			config.telegramToken, config.telegramWebhookSecret, config.telegramChats = "", "", nil
			if enabled {
				var saved telegramAccessConfig
				if json.Unmarshal(plain, &saved) != nil {
					return config, errors.New("saved Telegram configuration is invalid")
				}
				config.telegramToken, config.telegramWebhookSecret, config.telegramChats = saved.Token, saved.Secret, saved.Chats
			}
		case "tmdb":
			config.tmdbToken, config.tmdbURL = "", ""
			config.tmdbFromDefault = false
			if enabled {
				var saved tmdbAccessConfig
				if json.Unmarshal(plain, &saved) != nil {
					return config, errors.New("saved TMDB configuration is invalid")
				}
				config.tmdbToken, config.tmdbURL = saved.Token, saved.APIURL
				if config.tmdbToken == "" {
					config.tmdbToken = defaultTMDBToken
					config.tmdbFromDefault = true
				}
				config.tmdbURL = normalizeTMDBAPIURL(config.tmdbURL)
			}
		case "tvdb", "douban":
			var saved metadataAccessConfig
			if enabled && json.Unmarshal(plain, &saved) != nil {
				return config, errors.New("saved metadata configuration is invalid")
			}
			if provider == "tvdb" {
				config.tvdbKey, config.tvdbPIN, config.tvdbURL = saved.Token, saved.PIN, saved.APIURL
			} else {
				config.doubanToken, config.doubanURL = saved.Token, saved.APIURL
			}
		default:
			return config, errors.New("saved storage provider is unsupported")
		}
	}
	if err = rows.Err(); err != nil {
		return config, errors.New("could not finish reading saved storage configuration")
	}
	if err = validateIntegrationConfig(config); err != nil {
		return config, err
	}
	return config, nil
}

func (api *mediaAPI) registerStorageAccessRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/storage/access", api.protect(true, api.storageAccessStatus))
	mux.HandleFunc("PUT /api/v1/admin/storage/access/{provider}", api.protect(true, api.saveStorageAccess))
	mux.HandleFunc("POST /api/v1/admin/storage/access/{provider}/reset", api.protect(true, api.resetStorageAccess))
	mux.HandleFunc("POST /api/v1/admin/storage/access/{provider}/check", api.protect(true, api.checkStorageAccess))
}

func (api *mediaAPI) storageAccessStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if err := api.refreshIntegrationConfig(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_config_load_failed")
		return
	}
	runtime := api.integrationSnapshot()
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT provider,enabled FROM panelio_media.runtime_integrations WHERE server_id=$1`, api.serverID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	overrides := map[string]bool{}
	enabledProviders := map[string]bool{}
	for rows.Next() {
		var provider string
		var enabled bool
		if err = rows.Scan(&provider, &enabled); err != nil {
			rows.Close()
			writeError(w, http.StatusServiceUnavailable, "database_unavailable")
			return
		}
		overrides[provider] = true
		enabledProviders[provider] = enabled
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	rows.Close()
	config := runtime.config
	tmdbEnabled := config.tmdbToken != ""
	if overrides["tmdb"] {
		tmdbEnabled = enabledProviders["tmdb"]
	}
	defaultTokenAvailable := false
	if api.integrationDefaults != nil {
		defaultTokenAvailable = api.integrationDefaults.tmdbToken != ""
	}
	scraping, scrapeRevision, err := api.scrapingConfig(ctx)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scraping":             savedModule{Revision: scrapeRevision, Data: scraping},
		"revision":             runtime.revision,
		"encryption_available": len(config.transferKey) == 32,
		"local": map[string]any{
			"media_root": os.Getenv("PANELIO_MEDIA_ROOT"), "media_available": api.root != nil,
			"transfer_root": config.transferRoot, "transfer_available": runtime.transferRoot != nil,
			"qb_root": config.qbRoot, "qb_root_available": runtime.qbRoot != nil,
		},
		"google_drive": map[string]any{
			"configured": runtime.drive != nil && runtime.drive.enabled(), "client_id": config.driveClientID,
			"folder_id": config.driveFolderID, "has_client_secret": config.driveClientSecret != "",
			"has_refresh_token": config.driveRefreshToken != "", "database_override": overrides["google_drive"],
		},
		"qbittorrent": map[string]any{
			"configured": runtime.qb != nil && runtime.qb.enabled() && runtime.qbRoot != nil,
			"url":        config.qbURL, "username": config.qbUsername, "has_password": config.qbPassword != "",
			"completed_root": config.qbRoot, "database_override": overrides["qbittorrent"],
		},
		"telegram": map[string]any{"configured": runtime.telegram != nil && runtime.telegram.enabled(), "has_token": config.telegramToken != "", "has_secret": config.telegramWebhookSecret != "", "chat_ids": config.telegramChats, "database_override": overrides["telegram"]},
		"tmdb":     map[string]any{"configured": runtime.tmdb != nil && runtime.tmdb.token != "", "enabled": tmdbEnabled, "has_token": config.tmdbToken != "", "api_url": metadataEndpoint(normalizeTMDBAPIURL(config.tmdbURL), officialTMDBAPI), "database_override": overrides["tmdb"], "using_default_token": !overrides["tmdb"] || config.tmdbFromDefault, "default_token_available": defaultTokenAvailable},
		"tvdb":     map[string]any{"configured": config.tvdbKey != "", "has_token": config.tvdbKey != "", "has_pin": config.tvdbPIN != "", "api_url": metadataEndpoint(config.tvdbURL, "https://api4.thetvdb.com/v4")},
		"douban":   map[string]any{"configured": config.doubanURL != "", "has_token": config.doubanToken != "", "api_url": config.doubanURL},
	})
}

func (api *mediaAPI) saveStorageAccess(w http.ResponseWriter, r *http.Request, user mediaUser) {
	provider := r.PathValue("provider")
	if provider != "google_drive" && provider != "qbittorrent" && provider != "telegram" && provider != "tmdb" && provider != "tvdb" && provider != "douban" {
		writeError(w, http.StatusNotFound, "storage_provider_not_found")
		return
	}
	var input struct {
		Revision        *int64   `json:"revision"`
		Enabled         *bool    `json:"enabled"`
		ClientID        string   `json:"client_id"`
		ClientSecret    string   `json:"client_secret"`
		RefreshToken    string   `json:"refresh_token"`
		FolderID        *string  `json:"folder_id"`
		URL             string   `json:"url"`
		Username        string   `json:"username"`
		Password        string   `json:"password"`
		Token           string   `json:"token"`
		UseDefaultToken *bool    `json:"use_default_token"`
		APIURL          *string  `json:"api_url"`
		PIN             string   `json:"pin"`
		Secret          string   `json:"secret"`
		ChatIDs         []string `json:"chat_ids"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Enabled == nil {
		writeError(w, http.StatusBadRequest, "storage_provider_enabled_required")
		return
	}
	api.integrationMu.Lock()
	defer api.integrationMu.Unlock()
	runtime := api.integrationSnapshot()
	if input.Revision == nil || *input.Revision != runtime.revision {
		writeError(w, http.StatusConflict, "storage_config_conflict")
		return
	}
	if *input.Enabled && len(runtime.transferKey) != 32 {
		writeError(w, http.StatusConflict, "storage_config_key_required")
		return
	}
	config := runtime.config
	var payload []byte
	if provider == "google_drive" {
		if *input.Enabled {
			if input.ClientID != "" {
				config.driveClientID = strings.TrimSpace(input.ClientID)
			}
			if input.ClientSecret != "" {
				config.driveClientSecret = input.ClientSecret
			}
			if input.RefreshToken != "" {
				config.driveRefreshToken = input.RefreshToken
			}
			if input.FolderID != nil {
				config.driveFolderID = strings.TrimSpace(*input.FolderID)
			}
			if config.driveClientID == "" || config.driveClientSecret == "" || config.driveRefreshToken == "" {
				writeError(w, http.StatusBadRequest, "invalid_storage_provider_config")
				return
			}
			if runtime.transferRoot == nil {
				writeError(w, http.StatusConflict, "storage_transfer_root_unavailable")
				return
			}
			saved := driveAccessConfig{ClientID: config.driveClientID, ClientSecret: config.driveClientSecret, RefreshToken: config.driveRefreshToken, FolderID: config.driveFolderID}
			payload, _ = json.Marshal(saved)
		} else {
			if config.qbURL != "" {
				writeError(w, http.StatusConflict, "storage_disable_qb_first")
				return
			}
			config.driveClientID, config.driveClientSecret, config.driveRefreshToken, config.driveFolderID = "", "", "", ""
		}
	} else if provider == "telegram" {
		if *input.Enabled {
			if input.Token != "" {
				config.telegramToken = strings.TrimSpace(input.Token)
			}
			if input.Secret != "" {
				config.telegramWebhookSecret = strings.TrimSpace(input.Secret)
			}
			if input.ChatIDs != nil {
				config.telegramChats = input.ChatIDs
			}
			if config.telegramToken == "" {
				writeError(w, 400, "invalid_storage_provider_config")
				return
			}
			payload, _ = json.Marshal(telegramAccessConfig{config.telegramToken, config.telegramWebhookSecret, config.telegramChats})
		} else {
			config.telegramToken, config.telegramWebhookSecret, config.telegramChats = "", "", nil
		}
	} else if provider == "tmdb" {
		if *input.Enabled {
			if input.APIURL != nil {
				var e error
				config.tmdbURL, e = metadataAPIURL(*input.APIURL)
				if e != nil {
					writeError(w, 400, "invalid_storage_provider_config")
					return
				}
			}
			if input.Token != "" {
				config.tmdbToken = strings.TrimSpace(input.Token)
			}
			useDefault := input.UseDefaultToken != nil && *input.UseDefaultToken
			if useDefault {
				config.tmdbToken = ""
				if api.integrationDefaults != nil {
					config.tmdbToken = api.integrationDefaults.tmdbToken
				}
			}
			config.tmdbToken = normalizeTMDBCredential(config.tmdbToken)
			if (!useDefault && len(config.tmdbToken) < 16) || len(config.tmdbToken) > 2048 || strings.ContainsAny(config.tmdbToken, " \r\n\t") {
				writeError(w, 400, "invalid_storage_provider_config")
				return
			}
			storedToken := config.tmdbToken
			if useDefault {
				storedToken = ""
			}
			config.tmdbURL = normalizeTMDBAPIURL(config.tmdbURL)
			payload, _ = json.Marshal(tmdbAccessConfig{Token: storedToken, APIURL: config.tmdbURL})
		} else {
			config.tmdbToken = ""
		}
	} else if provider == "tvdb" || provider == "douban" {
		key, pin, endpoint := config.tvdbKey, config.tvdbPIN, config.tvdbURL
		if provider == "douban" {
			key, pin, endpoint = config.doubanToken, "", config.doubanURL
		}
		if *input.Enabled {
			if input.Token != "" {
				key = strings.TrimSpace(input.Token)
			}
			if input.PIN != "" {
				pin = strings.TrimSpace(input.PIN)
			}
			if input.APIURL != nil {
				var e error
				endpoint, e = metadataAPIURL(*input.APIURL)
				if e != nil {
					writeError(w, 400, "invalid_storage_provider_config")
					return
				}
			}
			if (provider == "tvdb" && key == "") || (provider == "douban" && endpoint == "") {
				writeError(w, 400, "invalid_storage_provider_config")
				return
			}
			payload, _ = json.Marshal(metadataAccessConfig{Token: key, PIN: pin, APIURL: endpoint})
		} else {
			key, pin, endpoint = "", "", ""
		}
		if provider == "tvdb" {
			config.tvdbKey, config.tvdbPIN, config.tvdbURL = key, pin, endpoint
		} else {
			config.doubanToken, config.doubanURL = key, endpoint
		}
	} else {
		if *input.Enabled {
			if input.URL != "" {
				config.qbURL = strings.TrimSpace(input.URL)
			}
			if input.Username != "" {
				config.qbUsername = strings.TrimSpace(input.Username)
			}
			if input.Password != "" {
				config.qbPassword = input.Password
			}
			if config.qbURL == "" || config.qbUsername == "" || config.qbPassword == "" {
				writeError(w, http.StatusBadRequest, "invalid_storage_provider_config")
				return
			}
			if runtime.qbRoot == nil {
				writeError(w, http.StatusConflict, "qb_completed_root_unavailable")
				return
			}
			if runtime.drive == nil || !runtime.drive.enabled() {
				writeError(w, http.StatusConflict, "google_drive_not_configured")
				return
			}
			saved := qbAccessConfig{URL: config.qbURL, Username: config.qbUsername, Password: config.qbPassword}
			payload, _ = json.Marshal(saved)
		} else {
			config.qbURL, config.qbUsername, config.qbPassword = "", "", ""
		}
	}
	if err := validateIntegrationConfig(config); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_storage_provider_config")
		return
	}
	var encrypted []byte
	var err error
	if *input.Enabled {
		encrypted, err = encryptIntegrationConfig(config.transferKey, payload, fmt.Sprintf("%d:%s", api.serverID, provider))
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "storage_config_encryption_failed")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err == nil {
		defer tx.Rollback(ctx)
		if !api.lockStorageConfig(w, ctx, tx, provider, *input.Revision) {
			return
		}
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.runtime_integrations(server_id,provider,enabled,encrypted_config,updated_by)
			VALUES($1,$2,$3,$4,$5) ON CONFLICT(server_id,provider) DO UPDATE SET enabled=EXCLUDED.enabled,
			encrypted_config=EXCLUDED.encrypted_config,updated_by=EXCLUDED.updated_by,updated_at=clock_timestamp()`, api.serverID, provider, *input.Enabled, encrypted, user.ID)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,'integration_configured',$3)`, api.serverID, user.ID, api.serverID)
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE panelio_media.integration_revisions SET revision=revision+1 WHERE server_id=$1`, api.serverID)
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_config_save_failed")
		return
	}
	api.publishIntegrationConfig(config, runtime.revision+1)
	api.recordSystemLog(r.Context(), "info", "configuration", "integration_saved")
	writeJSON(w, http.StatusOK, map[string]any{"revision": runtime.revision + 1, "saved": true})
}

func (api *mediaAPI) lockStorageConfig(w http.ResponseWriter, ctx context.Context, tx pgx.Tx, provider string, expected int64) bool {
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR UPDATE`, api.serverID).Scan(&revision); err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_config_save_failed")
		return false
	}
	if revision != expected {
		writeError(w, http.StatusConflict, "storage_config_conflict")
		return false
	}
	var pending bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.storage_jobs WHERE server_id=$1 AND ($2='google_drive' OR ($2='qbittorrent' AND kind='qb_upload')) AND status NOT IN ('completed','cancelled')) OR ($2='telegram' AND EXISTS(SELECT 1 FROM panelio_media.telegram_outbox WHERE server_id=$1 AND status IN ('queued','sending')))`, api.serverID, provider).Scan(&pending); err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_config_save_failed")
		return false
	}
	if pending {
		writeError(w, http.StatusConflict, "storage_config_jobs_pending")
		return false
	}
	return true
}

func (api *mediaAPI) resetStorageAccess(w http.ResponseWriter, r *http.Request, user mediaUser) {
	provider := r.PathValue("provider")
	if provider != "google_drive" && provider != "qbittorrent" {
		writeError(w, http.StatusNotFound, "storage_provider_not_found")
		return
	}
	var input struct {
		Revision *int64 `json:"revision"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	api.integrationMu.Lock()
	defer api.integrationMu.Unlock()
	runtime := api.integrationSnapshot()
	if input.Revision == nil || *input.Revision != runtime.revision {
		writeError(w, http.StatusConflict, "storage_config_conflict")
		return
	}
	config := runtime.config
	defaults := api.integrations
	if api.integrationDefaults != nil {
		defaults = *api.integrationDefaults
	}
	if provider == "google_drive" {
		config.driveClientID, config.driveClientSecret, config.driveRefreshToken, config.driveFolderID = defaults.driveClientID, defaults.driveClientSecret, defaults.driveRefreshToken, defaults.driveFolderID
	} else {
		config.qbURL, config.qbUsername, config.qbPassword = defaults.qbURL, defaults.qbUsername, defaults.qbPassword
	}
	if err := validateIntegrationConfig(config); err != nil {
		writeError(w, http.StatusConflict, "invalid_storage_provider_config")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, 503, "storage_config_save_failed")
		return
	}
	defer tx.Rollback(ctx)
	if !api.lockStorageConfig(w, ctx, tx, provider, *input.Revision) {
		return
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.runtime_integrations WHERE server_id=$1 AND provider=$2`, api.serverID, provider)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.integration_revisions SET revision=revision+1 WHERE server_id=$1`, api.serverID)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.audit_events(server_id,actor_id,action,target_id) VALUES($1,$2,'integration_configured',$3)`, api.serverID, user.ID, api.serverID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, 503, "storage_config_save_failed")
		return
	}
	api.publishIntegrationConfig(config, runtime.revision+1)
	writeJSON(w, 200, map[string]any{"revision": runtime.revision + 1, "saved": true})
}

func (api *mediaAPI) checkStorageAccess(w http.ResponseWriter, r *http.Request, user mediaUser) {
	provider := r.PathValue("provider")
	runtime := api.integrationSnapshot()
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var count int
	var err error
	var folder *driveFile
	switch provider {
	case "google_drive":
		if runtime.drive == nil || !runtime.drive.enabled() || runtime.transferRoot == nil {
			writeJSON(w, http.StatusOK, map[string]any{"configured": false, "connected": false, "error": "not_configured"})
			return
		}
		var files []driveFile
		root, e := runtime.drive.folderInfo(ctx, runtime.drive.folderID)
		err = e
		if err == nil {
			folder = &root
			files, _, err = runtime.drive.listFilesInSpace(ctx, root.ID, root.DriveID, "", "")
		}
		count = len(files)
	case "qbittorrent":
		if runtime.qb == nil || !runtime.qb.enabled() || runtime.qbRoot == nil {
			writeJSON(w, http.StatusOK, map[string]any{"configured": false, "connected": false, "error": "not_configured"})
			return
		}
		var torrents []qbTorrent
		torrents, err = runtime.qb.completed(ctx)
		count = len(torrents)
	default:
		writeError(w, http.StatusNotFound, "storage_provider_not_found")
		return
	}
	result := map[string]any{"configured": true, "connected": err == nil, "count": count}
	if folder != nil {
		result["space_kind"] = driveSpaceKind(*folder)
		result["drive_id"] = folder.DriveID
		result["folder_name"] = folder.Name
	}
	if err != nil {
		result["error"] = integrationCheckCode(err)
	}
	writeJSON(w, http.StatusOK, result)
}
