package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const sessionCookie = "panelio_media_session"

type loginWindow struct {
	count int
	until time.Time
}

func newMediaAPI(db *pgxpool.Pool, root *os.Root, serverID int64) *mediaAPI {
	dummy, err := bcrypt.GenerateFromPassword([]byte("invalid-credential-placeholder"), bcrypt.DefaultCost)
	if err != nil {
		panic("could not prepare password verification")
	}
	return &mediaAPI{
		db: db, root: root, serverID: serverID, secureCookies: true,
		loginSlots: make(chan struct{}, 2), loginAttempts: make(map[string]loginWindow),
		dummyHash: dummy, lineKey: "builtin", nodeKey: randomID(), nodeName: "内置媒体服务", startedAt: time.Now().UTC(),
	}
}

func (api *mediaAPI) allowLogin(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	now := time.Now()
	api.loginMu.Lock()
	defer api.loginMu.Unlock()
	entry := api.loginAttempts[host]
	if !now.Before(entry.until) {
		if len(api.loginAttempts) >= 4096 {
			for key, item := range api.loginAttempts {
				if !now.Before(item.until) {
					delete(api.loginAttempts, key)
				}
			}
			if len(api.loginAttempts) >= 4096 {
				return false
			}
		}
		entry = loginWindow{until: now.Add(time.Minute)}
	}
	if entry.count >= 10 {
		return false
	}
	entry.count++
	api.loginAttempts[host] = entry
	return true
}

func (api *mediaAPI) login(w http.ResponseWriter, r *http.Request) {
	allowedLogin, err := api.checkLogin(r.Context(), api.requestAddress(r))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "login_service_unavailable")
		return
	}
	if !allowedLogin {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "login_rate_limited")
		return
	}
	select {
	case api.loginSlots <- struct{}{}:
		defer func() { <-api.loginSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "login_busy")
		return
	}
	var credentials struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		UseCookie bool   `json:"use_cookie"`
	}
	if !decodeJSON(w, r, &credentials) {
		return
	}
	if trace := requestObservation(r); trace != nil {
		trace.Username = safeLogText(credentials.Username, 128)
	}
	if credentials.UseCookie && r.Header.Get("X-Panelio-CSRF") != "1" {
		writeError(w, http.StatusForbidden, "csrf_required")
		return
	}
	if len(credentials.Username) < 1 || len(credentials.Username) > 128 ||
		len(credentials.Password) < 1 || len(credentials.Password) > 72 {
		writeError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var user mediaUser
	var hash []byte
	var allowed bool
	err = api.db.QueryRow(ctx, `SELECT id, server_id, username, is_admin, allow_download, password_hash,
		NOT disabled AND (valid_until IS NULL OR valid_until > clock_timestamp())
		FROM panelio_media.users WHERE server_id = $1 AND username = $2`,
		api.serverID, credentials.Username).Scan(&user.ID, &user.ServerID, &user.Username,
		&user.IsAdmin, &user.AllowDownload, &hash, &allowed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	if err == nil {
		if trace := requestObservation(r); trace != nil {
			trace.UserID = user.ID
		}
	}
	if len(hash) == 0 {
		hash = api.dummyHash
	}
	match := bcrypt.CompareHashAndPassword(hash, []byte(credentials.Password)) == nil
	credentials.Password = ""
	if err != nil || !allowed || !match {
		writeError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		writeError(w, http.StatusInternalServerError, "session_creation_failed")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	tokenHash := sha256.Sum256([]byte(token))
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer tx.Rollback(ctx)
	// Serialize session creation against account changes, then recheck access.
	err = tx.QueryRow(ctx, `SELECT NOT disabled AND
		(valid_until IS NULL OR valid_until > clock_timestamp())
		FROM panelio_media.users WHERE server_id = $1 AND id = $2 FOR UPDATE`,
		api.serverID, user.ID).Scan(&allowed)
	if err != nil || !allowed {
		writeError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sessions
		WHERE server_id = $1 AND user_id = $2 AND
		(expires_at <= clock_timestamp() OR token_hash IN (
			SELECT token_hash FROM panelio_media.sessions
			WHERE server_id = $1 AND user_id = $2 ORDER BY created_at DESC OFFSET 19))`,
		api.serverID, user.ID)
	expires := time.Now().UTC().Add(7 * 24 * time.Hour)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.sessions (token_hash, server_id, user_id, expires_at)
			VALUES ($1, $2, $3, $4)`, tokenHash[:], api.serverID, user.ID, expires)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "session_creation_failed")
		return
	}
	if trace := requestObservation(r); trace != nil {
		trace.UserID = user.ID
	}
	if credentials.UseCookie {
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
			Secure: api.secureCookies, SameSite: http.SameSiteStrictMode,
			Expires: expires, MaxAge: 7 * 24 * 60 * 60,
		})
		writeJSON(w, http.StatusOK, map[string]any{"user": user, "expires_at": expires})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "access_token": token, "expires_at": expires})
}

func mediaBrowserAuthorization(r *http.Request) string {
	for _, name := range []string{"Authorization", "X-Emby-Authorization", "X-MediaBrowser-Authorization"} {
		if value := r.Header.Get(name); value != "" {
			return value
		}
	}
	return ""
}

func requestToken(r *http.Request) (string, bool) {
	if header := mediaBrowserAuthorization(r); header != "" {
		parts := strings.Fields(header)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return parts[1], false
		}
		if len(parts) > 0 && strings.EqualFold(parts[0], "MediaBrowser") {
			if token := mediaBrowserParameter(header, "Token"); token != "" {
				return token, false
			}
		}
	}
	if token := r.Header.Get("X-Emby-Token"); token != "" {
		return token, false
	}
	if token := r.Header.Get("X-MediaBrowser-Token"); token != "" {
		return token, false
	}
	if isEmbyPath(r.URL.Path) {
		if token := r.URL.Query().Get("api_key"); token != "" {
			return token, false
		}
	}
	cookie, err := r.Cookie(sessionCookie)
	if err == nil {
		return cookie.Value, true
	}
	return "", false
}

func mediaBrowserParameter(header, name string) string {
	marker := strings.ToLower(name) + `="`
	lower := strings.ToLower(header)
	index := strings.Index(lower, marker)
	if index < 0 {
		return ""
	}
	start := index + len(marker)
	end := strings.IndexByte(header[start:], '"')
	if end < 0 {
		return ""
	}
	return header[start : start+end]
}
func embyTokenRequest(r *http.Request) bool {
	if r.Header.Get("X-Emby-Token") != "" || r.Header.Get("X-MediaBrowser-Token") != "" {
		return true
	}
	if isEmbyPath(r.URL.Path) && r.URL.Query().Get("api_key") != "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(mediaBrowserAuthorization(r)), "mediabrowser ")
}

func (api *mediaAPI) touchEmbyConnection(r *http.Request, user mediaUser, token string) {
	if !embyTokenRequest(r) {
		return
	}
	client := safeLogText(r.Header.Get("X-Emby-Client"), 128)
	if client == "" {
		client = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Client"), 128)
	}
	device := safeLogText(r.Header.Get("X-Emby-Device-Name"), 128)
	if device == "" {
		device = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Device"), 128)
	}
	deviceID := safeLogText(r.Header.Get("X-Emby-Device-Id"), 128)
	if deviceID == "" {
		deviceID = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "DeviceId"), 128)
	}
	version := safeLogText(r.Header.Get("X-Emby-Client-Version"), 64)
	if version == "" {
		version = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Version"), 64)
	}
	sum := sha256.Sum256([]byte(token))
	connection := hex.EncodeToString(sum[:])
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	_, _ = api.db.Exec(ctx, `INSERT INTO panelio_media.emby_connections(token_hash,server_id,user_id,connection_id,client,version,device,device_id)
	 VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(token_hash) DO UPDATE SET last_seen_at=clock_timestamp(),client=EXCLUDED.client,version=EXCLUDED.version,device=EXCLUDED.device,device_id=EXCLUDED.device_id`, sum[:], api.serverID, user.ID, connection, client, version, device, deviceID)
}

func (api *mediaAPI) protect(admin bool, next func(http.ResponseWriter, *http.Request, mediaUser)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, cookie := requestToken(r)
		if cookie && r.Method != http.MethodGet && r.Method != http.MethodHead &&
			r.Header.Get("X-Panelio-CSRF") != "1" {
			writeError(w, http.StatusForbidden, "csrf_required")
			return
		}
		raw, decodeErr := base64.RawURLEncoding.DecodeString(token)
		if decodeErr != nil || len(raw) != 32 || len(token) != 43 {
			writeError(w, http.StatusUnauthorized, "authentication_required")
			return
		}
		sum := sha256.Sum256([]byte(token))
		ctx, cancel := databaseContext(r.Context())
		var user mediaUser
		err := api.db.QueryRow(ctx, `SELECT u.id, u.server_id, u.username, u.is_admin,u.allow_download
			FROM panelio_media.sessions s JOIN panelio_media.users u
			ON u.server_id = s.server_id AND u.id = s.user_id
			WHERE s.server_id = $1 AND s.token_hash = $2
			AND s.expires_at > clock_timestamp() AND NOT u.disabled
			AND (u.valid_until IS NULL OR u.valid_until > clock_timestamp())`,
			api.serverID, sum[:]).Scan(&user.ID, &user.ServerID, &user.Username, &user.IsAdmin, &user.AllowDownload)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "authentication_required")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "database_unavailable")
			return
		}
		if admin && !user.IsAdmin {
			writeError(w, http.StatusForbidden, "admin_required")
			return
		}
		if embyTokenRequest(r) {
			api.touchEmbyConnection(r, user, token)
		}
		if api.integrationRuntime.Load() != nil && strings.HasPrefix(r.URL.Path, "/api/v1/admin/") {
			if err := api.refreshIntegrationConfig(r.Context()); err != nil {
				writeError(w, 503, "storage_config_load_failed")
				return
			}
		}
		if trace := requestObservation(r); trace != nil {
			trace.UserID = user.ID
			trace.Username = user.Username
		}
		next(w, r, user)
	}
}

func (api *mediaAPI) logout(w http.ResponseWriter, r *http.Request, user mediaUser) {
	token, _ := requestToken(r)
	sum := sha256.Sum256([]byte(token))
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if _, err := api.db.Exec(ctx, `DELETE FROM panelio_media.sessions
		WHERE server_id = $1 AND token_hash = $2`, api.serverID, sum[:]); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: api.secureCookies, SameSite: http.SameSiteStrictMode,
	})
	w.WriteHeader(http.StatusNoContent)
}
