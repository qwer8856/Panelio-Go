package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const dotNetUnixEpoch = int64(62135596800)

func embyTicks(value *time.Time) int64 {
	if value == nil {
		return 0
	}
	return (value.Unix()+dotNetUnixEpoch)*10_000_000 + int64(value.Nanosecond()/100)
}
func embyUUID(serverID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("panelio-emby-server-v1:%d", serverID)))
	data := sum[:16]
	data[6] = (data[6] & 0x0f) | 0x50
	data[8] = (data[8] & 0x3f) | 0x80
	text := hex.EncodeToString(data)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}
func embyHeaderValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	return strings.ReplaceAll(value, `"`, `\"`)
}

func (api *mediaAPI) registerEmbyRoutes(mux *http.ServeMux) {
	register := func(pattern string, handler http.HandlerFunc) {
		parts := strings.Split(pattern, "/")
		for i := 1; i < len(parts); i++ {
			if !strings.HasPrefix(parts[i], "{") {
				parts[i] = strings.ToLower(parts[i])
			}
		}
		mux.HandleFunc(strings.Join(parts, "/"), handler)
	}
	for _, prefix := range []string{"", "/emby"} {
		register("GET "+prefix+"/System/Info/Public", api.embyPublicInfo)
		register("POST "+prefix+"/Users/AuthenticateByName", api.embyAuthenticate)
		register("GET "+prefix+"/System/Info", api.protect(false, api.embySystemInfo))
		register("GET "+prefix+"/Users/Me", api.protect(false, api.embyUserMe))
		register("GET "+prefix+"/Users/{userID}/Views", api.protect(false, api.embyViews))
		register("GET "+prefix+"/Users/{userID}/Items", api.protect(false, api.embyItems))
		register("GET "+prefix+"/Users/{userID}/Items/{itemID}", api.protect(false, api.embyItemGet))
		register("GET "+prefix+"/Users/{userID}/Items/{itemID}/PlaybackPosition", api.protect(false, api.embyPlaybackPosition))
		register("GET "+prefix+"/Users/{userID}/Items/{itemID}/UserData", api.protect(false, api.embyUserDataGet))
		register("POST "+prefix+"/Users/{userID}/Items/{itemID}/UserData", api.protect(false, api.embyUserDataPost))
		register("POST "+prefix+"/Users/{userID}/Items/{itemID}/Played", api.protect(false, api.embyPlayed))
		register("GET "+prefix+"/Items", api.protect(false, api.embyItems))
		register("GET "+prefix+"/Items/{itemID}", api.protect(false, api.embyItemGet))
		register("GET "+prefix+"/Items/{itemID}/PlaybackInfo", api.protect(false, api.embyPlaybackInfo))
		register("POST "+prefix+"/Items/{itemID}/PlaybackInfo", api.protect(false, api.embyPlaybackInfo))
		register("GET "+prefix+"/Items/{itemID}/Images/Primary", api.protect(false, api.embyImage))
		register("GET "+prefix+"/Shows/{itemID}/Seasons", api.protect(false, api.embyShowChildren))
		register("GET "+prefix+"/Shows/{itemID}/Episodes", api.protect(false, api.embyShowChildren))
		register("GET "+prefix+"/Items/{itemID}/Download", api.protect(false, api.embyDownload))
		register("GET "+prefix+"/Videos/{itemID}/stream", api.protect(false, api.embyStream))
		register("GET "+prefix+"/Sessions", api.protect(false, api.embySessions))
		register("POST "+prefix+"/Sessions/Playing", api.protect(false, api.embyPlaying))
		register("POST "+prefix+"/Sessions/Playing/Progress", api.protect(false, api.embyProgress))
		register("POST "+prefix+"/Sessions/Playing/Stopped", api.protect(false, api.embyStopped))
		register("POST "+prefix+"/Sessions/Capabilities/Full", api.protect(false, api.embyCapabilities))
	}
}

func (api *mediaAPI) embyPublicInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"LocalAddress": "", "ServerName": "Panelio", "Version": "0.12.0", "OperatingSystem": "Linux", "Id": embyUUID(api.serverID), "StartupWizardCompleted": true, "SupportsRemoteControl": false, "SupportsLibraryMonitor": false, "WebSocketPortNumber": 0})
}
func (api *mediaAPI) embySystemInfo(w http.ResponseWriter, r *http.Request, user mediaUser) {
	writeJSON(w, 200, map[string]any{"ServerName": "Panelio", "Version": "0.12.0", "OperatingSystem": "Linux", "Id": embyUUID(api.serverID), "CanSelfRestart": false, "CanSelfUpdate": false, "HasPendingRestart": false, "IsShuttingDown": false, "SupportsLibraryMonitor": false})
}
func (api *mediaAPI) embyAuthenticate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"Username"`
		UserName string `json:"UserName"`
		Password string `json:"Password"`
		Pw       string `json:"Pw"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	username := input.Username
	if username == "" {
		username = input.UserName
	}
	password := input.Password
	if password == "" {
		password = input.Pw
	}
	if len(username) < 1 || len(username) > 128 || len(password) < 1 || len(password) > 72 {
		writeError(w, 401, "invalid_credentials")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var user mediaUser
	var hash []byte
	var allowed bool
	err := api.db.QueryRow(ctx, `SELECT id,server_id,username,is_admin,allow_download,password_hash,NOT disabled AND (valid_until IS NULL OR valid_until>clock_timestamp()) FROM panelio_media.users WHERE server_id=$1 AND username=$2`, api.serverID, username).Scan(&user.ID, &user.ServerID, &user.Username, &user.IsAdmin, &user.AllowDownload, &hash, &allowed)
	if err != nil {
		hash = api.dummyHash
	}
	matched := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	password = ""
	if err != nil || !allowed || !matched {
		writeError(w, 401, "invalid_credentials")
		return
	}
	tokenBytes := make([]byte, 32)
	if _, err = rand.Read(tokenBytes); err != nil {
		writeError(w, 500, "session_creation_failed")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	sum := sha256.Sum256([]byte(token))
	expires := time.Now().UTC().Add(7 * 24 * time.Hour)
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	if err = tx.QueryRow(ctx, `SELECT NOT disabled AND(valid_until IS NULL OR valid_until>clock_timestamp()) FROM panelio_media.users WHERE server_id=$1 AND id=$2 FOR UPDATE`, api.serverID, user.ID).Scan(&allowed); err != nil || !allowed {
		writeError(w, 401, "invalid_credentials")
		return
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sessions WHERE server_id=$1 AND user_id=$2 AND(expires_at<=clock_timestamp() OR token_hash IN(SELECT token_hash FROM panelio_media.sessions WHERE server_id=$1 AND user_id=$2 ORDER BY created_at DESC OFFSET 19))`, api.serverID, user.ID)
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.sessions(token_hash,server_id,user_id,expires_at) VALUES($1,$2,$3,$4)`, sum[:], api.serverID, user.ID, expires)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if catalogError(w, err) {
		return
	}
	if trace := requestObservation(r); trace != nil {
		trace.UserID = user.ID
		trace.Username = user.Username
	}
	client := safeLogText(r.Header.Get("X-Emby-Client"), 128)
	if client == "" {
		client = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Client"), 128)
	}
	if client == "" {
		client = "Emby compatible client"
	}
	device := safeLogText(r.Header.Get("X-Emby-Device-Name"), 128)
	if device == "" {
		device = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Device"), 128)
	}
	deviceID := safeLogText(r.Header.Get("X-Emby-Device-Id"), 128)
	if deviceID == "" {
		deviceID = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "DeviceId"), 128)
	}
	if deviceID == "" {
		deviceID = "unknown"
	}
	version := safeLogText(r.Header.Get("X-Emby-Client-Version"), 64)
	if version == "" {
		version = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "Version"), 64)
	}
	connection := hex.EncodeToString(sum[:])
	_, _ = api.db.Exec(ctx, `INSERT INTO panelio_media.emby_connections(token_hash,server_id,user_id,connection_id,client,version,device,device_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(token_hash) DO NOTHING`, sum[:], api.serverID, user.ID, connection, client, version, device, deviceID)
	w.Header().Set("X-Emby-Authorization", `MediaBrowser UserId="`+strconv.FormatInt(user.ID, 10)+`", Client="`+embyHeaderValue(client)+`", Device="`+embyHeaderValue(device)+`", DeviceId="`+embyHeaderValue(deviceID)+`", Version="`+embyHeaderValue(version)+`", Token="`+token+`"`)
	writeJSON(w, 200, map[string]any{"User": api.embyUserDTO(user), "AccessToken": token, "ServerId": embyUUID(api.serverID), "SessionInfo": map[string]any{"Id": connection, "UserId": strconv.FormatInt(user.ID, 10), "UserName": user.Username, "Client": client, "DeviceName": device, "DeviceId": deviceID, "ApplicationVersion": version}})
}
func (api *mediaAPI) embyUserDTO(user mediaUser) map[string]any {
	return map[string]any{"Name": user.Username, "ServerId": embyUUID(api.serverID), "Id": strconv.FormatInt(user.ID, 10), "HasPassword": true, "HasConfiguredPassword": true, "HasConfiguredEasyPassword": false, "EnableAutoLogin": false, "Policy": map[string]any{"IsAdministrator": user.IsAdmin, "IsHidden": false, "IsDisabled": false, "EnableRemoteControlOfOtherUsers": false, "EnableLiveTvManagement": false, "EnableMediaPlayback": true, "EnableAudioPlaybackTranscoding": false, "EnableVideoPlaybackTranscoding": false, "EnablePlaybackRemuxing": false, "EnableContentDeletion": false, "EnableContentDownloading": user.AllowDownload, "EnableSyncTranscoding": false, "EnableMediaConversion": false, "EnableAllDevices": true, "EnableAllChannels": false, "EnableAllFolders": true, "EnablePublicSharing": false, "InvalidLoginAttemptCount": 0, "LoginAttemptsBeforeLockout": 0, "MaxActiveSessions": 0, "AuthenticationProviderId": "DefaultAuthenticationProvider", "PasswordResetProviderId": "DefaultPasswordResetProvider"}}
}

func embyUserID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("userID"), 10, 64)
}
func embyItemID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("itemID"), 10, 64)
}
func (api *mediaAPI) embyAuthorizeUser(w http.ResponseWriter, r *http.Request, user mediaUser) bool {
	text := r.PathValue("userID")
	if text == "" || text == "Me" {
		return true
	}
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id != user.ID {
		writeError(w, 403, "media_access_denied")
		return false
	}
	return true
}
func (api *mediaAPI) embyUserMe(w http.ResponseWriter, r *http.Request, user mediaUser) {
	writeJSON(w, 200, api.embyUserDTO(user))
}
func (api *mediaAPI) embyViews(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT l.id,l.name,l.media_type,count(DISTINCT i.id),l.revision,(l.cover_content IS NOT NULL OR l.cover_url<>'') FROM panelio_media.libraries l LEFT JOIN panelio_media.sources s ON s.server_id=l.server_id AND s.library_id=l.id AND s.enabled LEFT JOIN panelio_media.source_entries e ON e.server_id=s.server_id AND e.source_id=s.id LEFT JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id AND i.available WHERE l.server_id=$1 AND l.enabled GROUP BY l.id,l.name,l.media_type ORDER BY l.id`, api.serverID)
	if catalogError(w, err) {
		return
	}
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var name, mediaType string
		var children int64
		var revision int64
		var hasCover bool
		if err = rows.Scan(&id, &name, &mediaType, &children, &revision, &hasCover); err != nil {
			break
		}
		items = append(items, map[string]any{"Name": name, "ServerId": embyUUID(api.serverID), "Id": libraryCollectionID(id), "Type": "CollectionFolder", "CollectionType": map[string]string{"movie": "movies", "tv": "tvshows", "mixed": "mixed"}[mediaType], "IsFolder": true, "ChildCount": children})
		if hasCover {
			items[len(items)-1]["ImageTags"] = map[string]string{"Primary": strconv.FormatInt(revision, 10)}
		}
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"Items": items, "TotalRecordCount": len(items)})
}

type embyItemRecord struct {
	id, libraryID                                      int64
	name, title, path, mediaType, matchedTitle, poster string
	storage                                            string
	size, duration                                     int64
	modified                                           *time.Time
	streams                                            json.RawMessage
	playCount                                          int
	position                                           int64
	played, favorite                                   bool
}

func (api *mediaAPI) loadEmbyItem(ctx context.Context, user mediaUser, id int64) (embyItemRecord, error) {
	var item embyItemRecord
	err := api.db.QueryRow(ctx, `SELECT i.id,s.library_id,i.title,CASE WHEN i.storage_kind='google_drive' THEN i.remote_path ELSE i.relative_path END,i.storage_kind,i.size_bytes,i.modified_at,coalesce(i.duration_ms,0),i.media_streams,coalesce(m.media_type,''),coalesce(c.title,''),coalesce(c.data->>'poster_path',''),coalesce(p.position_ms,0),coalesce(p.play_count,0),coalesce(p.finished,false),coalesce(p.is_favorite,false)
	 FROM panelio_media.items i JOIN panelio_media.source_entries e ON e.server_id=i.server_id AND e.item_id=i.id JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
	 LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
	 LEFT JOIN panelio_media.progress p ON p.server_id=i.server_id AND p.item_id=i.id AND p.user_id=$3
	 WHERE i.server_id=$1 AND i.id=$2 AND i.available AND s.enabled AND l.enabled ORDER BY s.id LIMIT 1`, api.serverID, id, user.ID).Scan(&item.id, &item.libraryID, &item.title, &item.path, &item.storage, &item.size, &item.modified, &item.duration, &item.streams, &item.mediaType, &item.matchedTitle, &item.poster, &item.position, &item.playCount, &item.played, &item.favorite)
	return item, err
}
func (api *mediaAPI) embyUserData(ctx context.Context, userID, itemID int64) (map[string]any, error) {
	var position int64
	var plays int
	var finished, favorite bool
	err := api.db.QueryRow(ctx, `SELECT position_ms,play_count,finished,is_favorite FROM panelio_media.progress WHERE server_id=$1 AND user_id=$2 AND item_id=$3`, api.serverID, userID, itemID).Scan(&position, &plays, &finished, &favorite)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{"PlaybackPositionTicks": int64(0), "PlayCount": 0, "Played": false, "IsFavorite": false, "Likes": false, "PlayPercentage": float64(0)}, nil
	}
	if err != nil {
		return nil, err
	}
	var duration int64
	_ = api.db.QueryRow(ctx, `SELECT coalesce(duration_ms,0) FROM panelio_media.items WHERE server_id=$1 AND id=$2`, api.serverID, itemID).Scan(&duration)
	percentage := float64(0)
	if duration > 0 {
		percentage = min(100, float64(position)*100/float64(duration))
	}
	return map[string]any{"PlaybackPositionTicks": position * 10000, "PlayCount": plays, "Played": finished, "IsFavorite": favorite, "Likes": favorite, "PlayPercentage": percentage}, nil
}
func embyItemDTO(item embyItemRecord, serverID int64, userData map[string]any) map[string]any {
	name := item.title
	typ := "Movie"
	if item.mediaType == "tv" {
		typ = "Episode"
	}
	if item.matchedTitle != "" {
		name = item.matchedTitle
	}
	container := strings.TrimPrefix(strings.ToLower(path.Ext(item.path)), ".")
	if container == "" {
		container = strings.TrimPrefix(strings.ToLower(path.Ext(item.path)), ".")
	}
	result := map[string]any{"Name": name, "OriginalTitle": item.title, "ServerId": embyUUID(serverID), "Id": strconv.FormatInt(item.id, 10), "Type": typ, "MediaType": "Video", "IsFolder": false, "Path": "/Videos/" + strconv.FormatInt(item.id, 10) + "/stream", "Size": item.size, "Container": container, "RunTimeTicks": item.duration * 10000, "DateCreated": item.modified, "MediaStreams": []any{}, "UserData": userData}
	var mediaStreams []any
	if json.Unmarshal(item.streams, &mediaStreams) == nil {
		result["MediaStreams"] = mediaStreams
	}
	if item.libraryID > 0 {
		result["ParentId"] = libraryCollectionID(item.libraryID)
	}
	if item.poster != "" {
		result["ImageTags"] = map[string]string{"Primary": item.poster}
	}
	return result
}
func (api *mediaAPI) embyItems(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	parentText := r.URL.Query().Get("ParentId")
	if parentText == "" {
		parentText = r.URL.Query().Get("ParentID")
	}
	if api.embyLibraryChildren(w, r, user, parentText) {
		return
	}
	parent := int64(0)
	if parentText != "" {
		parsed, err := strconv.ParseInt(strings.TrimPrefix(parentText, "library-"), 10, 64)
		if err != nil || parsed <= 0 {
			writeError(w, 400, "invalid_item_filter")
			return
		}
		parent = parsed
	}
	limit, offset := 100, 0
	var err error
	if text := r.URL.Query().Get("Limit"); text != "" {
		limit, err = strconv.Atoi(text)
		if err != nil || limit < 1 || limit > 500 {
			writeError(w, 400, "invalid_limit")
			return
		}
	}
	if text := r.URL.Query().Get("StartIndex"); text != "" {
		offset, err = strconv.Atoi(text)
		if err != nil || offset < 0 || offset > 1000000 {
			writeError(w, 400, "invalid_offset")
			return
		}
	}
	search := r.URL.Query().Get("SearchTerm")
	if len(search) > 200 {
		writeError(w, 400, "invalid_item_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var total int64
	err = api.db.QueryRow(ctx, `SELECT count(DISTINCT i.id) FROM panelio_media.items i JOIN panelio_media.source_entries e ON e.server_id=i.server_id AND e.item_id=i.id JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE i.server_id=$1 AND i.available AND s.enabled AND l.enabled AND ($2::bigint=0 OR l.id=$2) AND ($3='' OR strpos(lower(i.title),lower($3))>0)`, api.serverID, parent, search).Scan(&total)
	if catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT DISTINCT ON(i.id) i.id,s.library_id,i.title,CASE WHEN i.storage_kind='google_drive' THEN i.remote_path ELSE i.relative_path END,i.storage_kind,i.size_bytes,i.modified_at,coalesce(i.duration_ms,0),i.media_streams,coalesce(m.media_type,''),coalesce(c.title,''),coalesce(c.data->>'poster_path',''),coalesce(p.position_ms,0),coalesce(p.play_count,0),coalesce(p.finished,false),coalesce(p.is_favorite,false)
	 FROM panelio_media.items i JOIN panelio_media.source_entries e ON e.server_id=i.server_id AND e.item_id=i.id JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
	 LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language LEFT JOIN panelio_media.progress p ON p.server_id=i.server_id AND p.user_id=$2 AND p.item_id=i.id
	 WHERE i.server_id=$1 AND i.available AND s.enabled AND l.enabled AND ($3=0 OR s.library_id=$3) AND ($4='' OR strpos(lower(i.title),lower($4))>0)
	 ORDER BY i.id,s.library_id LIMIT $5 OFFSET $6`, api.serverID, user.ID, parent, search, limit, offset)
	if catalogError(w, err) {
		return
	}
	items := []map[string]any{}
	seen := map[int64]bool{}
	for rows.Next() {
		var item embyItemRecord
		var streams []byte
		if err = rows.Scan(&item.id, &item.libraryID, &item.title, &item.path, &item.storage, &item.size, &item.modified, &item.duration, &streams, &item.mediaType, &item.matchedTitle, &item.poster, &item.position, &item.playCount, &item.played, &item.favorite); err != nil {
			break
		}
		if seen[item.id] {
			continue
		}
		seen[item.id] = true
		ud := map[string]any{"PlaybackPositionTicks": item.position * 10000, "PlayCount": item.playCount, "Played": item.played, "IsFavorite": item.favorite, "Likes": item.favorite}
		dto := embyItemDTO(item, api.serverID, ud)
		var decoded any
		if json.Unmarshal(streams, &decoded) == nil {
			dto["MediaStreams"] = decoded
		}
		items = append(items, dto)
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	for _, item := range items {
		item["ItemCount"] = len(items)
	}
	writeJSON(w, 200, map[string]any{"Items": items, "TotalRecordCount": total, "StartIndex": offset, "Limit": limit, "ServerId": embyUUID(api.serverID)})
}
func (api *mediaAPI) embyItemGet(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	if api.embyWorkGet(w, r, user) {
		return
	}
	if text := r.PathValue("itemID"); strings.HasPrefix(text, "library-") {
		id, e := strconv.ParseInt(strings.TrimPrefix(text, "library-"), 10, 64)
		if e != nil || id <= 0 {
			writeError(w, 404, "item_not_found")
			return
		}
		ctx, cancel := databaseContext(r.Context())
		defer cancel()
		folder, e := api.embyLibrary(ctx, id)
		if errors.Is(e, pgx.ErrNoRows) {
			writeError(w, 404, "item_not_found")
			return
		}
		if !catalogError(w, e) {
			writeJSON(w, 200, folder)
		}
		return
	}
	id, err := embyItemID(r)
	if err != nil || id <= 0 {
		writeError(w, 404, "item_not_found")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	item, err := api.loadEmbyItem(ctx, user, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "item_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	ud, err := api.embyUserData(ctx, user.ID, id)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, embyItemDTO(item, api.serverID, ud))
}
func (api *mediaAPI) embyPlaybackPosition(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	data, err := api.embyUserData(ctx, user.ID, id)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"PlaybackPositionTicks": data["PlaybackPositionTicks"]})
}
func (api *mediaAPI) embyUserDataGet(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	data, err := api.embyUserData(ctx, user.ID, id)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, data)
}
func (api *mediaAPI) embyUserDataPost(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	var input struct {
		PlaybackPositionTicks int64 `json:"PlaybackPositionTicks"`
		Played                bool  `json:"Played"`
		IsFavorite            *bool `json:"IsFavorite"`
		PlayCount             int   `json:"PlayCount"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.PlaybackPositionTicks < 0 || input.PlaybackPositionTicks > 365*24*60*60*10_000_000 || input.PlayCount < 0 || input.PlayCount > 100000 {
		writeError(w, 400, "invalid_progress")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if err = api.saveEmbyProgress(ctx, user.ID, id, input.PlaybackPositionTicks/10000, input.Played, input.IsFavorite, input.PlayCount, false); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "item_not_found")
		} else {
			catalogError(w, err)
		}
		return
	}
	data, err := api.embyUserData(ctx, user.ID, id)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, data)
}
func (api *mediaAPI) embyPlayed(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !api.embyAuthorizeUser(w, r, user) {
		return
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if err = api.saveEmbyProgress(ctx, user.ID, id, 0, true, nil, -1, true); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 404, "item_not_found")
		} else {
			catalogError(w, err)
		}
		return
	}
	w.WriteHeader(204)
}

func (api *mediaAPI) embyPlaybackInfo(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if r.Method == http.MethodPost {
		var body map[string]json.RawMessage
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, 400, "invalid_playback_info")
			return
		}
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	item, err := api.loadEmbyItem(ctx, user, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "item_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	api.autoProbe(r.Context(), id)
	playSession := randomID()
	token, _ := requestToken(r)
	tokenHash := sha256.Sum256([]byte(token))
	deviceID := safeLogText(r.Header.Get("X-Emby-Device-Id"), 128)
	if deviceID == "" {
		deviceID = safeLogText(mediaBrowserParameter(mediaBrowserAuthorization(r), "DeviceId"), 128)
	}
	client := safeLogText(r.Header.Get("X-Emby-Client"), 128)
	device := safeLogText(r.Header.Get("X-Emby-Device-Name"), 128)
	_, err = api.db.Exec(ctx, `INSERT INTO panelio_media.playback_sessions(id,server_id,user_id,item_id,auth_hash,device_id,client,device,line_key,state) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'prepared')`, playSession, api.serverID, user.ID, id, tokenHash[:], deviceID, client, device, api.requestLine(r))
	if catalogError(w, err) {
		return
	}
	streamURL := fmt.Sprintf("/Videos/%d/stream?static=true&mediaSourceId=%d", id, id)
	source := map[string]any{"Protocol": "Http", "Id": strconv.FormatInt(id, 10), "Path": streamURL, "Type": "Default", "Container": strings.TrimPrefix(strings.ToLower(path.Ext(item.path)), "."), "Size": item.size, "Name": item.title, "IsRemote": item.storage == "google_drive", "SupportsDirectPlay": true, "SupportsDirectStream": true, "SupportsTranscoding": false, "RequiresOpening": false, "RequiresClosing": false, "ReadAtNativeFramerate": true, "MediaStreams": []any{}, "RunTimeTicks": item.duration * 10000}
	var mediaStreams []any
	if json.Unmarshal(item.streams, &mediaStreams) == nil {
		source["MediaStreams"] = mediaStreams
	}
	writeJSON(w, 200, map[string]any{"MediaSources": []any{source}, "PlaySessionId": playSession, "ErrorCode": "Success", "DirectPlay": true, "DirectStream": true, "Transcoding": false, "Item": embyItemDTO(item, api.serverID, map[string]any{"PlaybackPositionTicks": 0, "Played": false, "PlayCount": 0})})
}
func (api *mediaAPI) embyAllowDownload(ctx context.Context, userID int64) bool {
	var allowed bool
	err := api.db.QueryRow(ctx, `SELECT allow_download FROM panelio_media.users WHERE server_id=$1 AND id=$2`, api.serverID, userID).Scan(&allowed)
	return err == nil && allowed
}
func (api *mediaAPI) embyDownload(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if !user.IsAdmin && !api.embyAllowDownload(r.Context(), user.ID) {
		writeError(w, 403, "media_access_denied")
		return
	}
	api.embyStream(w, r, user)
}
func (api *mediaAPI) embyStream(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, err := embyItemID(r)
	if err != nil || id <= 0 {
		writeError(w, 404, "item_not_found")
		return
	}
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	api.stream(w, r, user)
}

type embyPlaybackReport struct {
	ItemID        string `json:"ItemId"`
	UserID        string `json:"UserId"`
	PlaySessionID string `json:"PlaySessionId"`
	PositionTicks int64  `json:"PositionTicks"`
	IsPaused      bool   `json:"IsPaused"`
	Played        bool   `json:"Played"`
	PlayCount     int    `json:"PlayCount"`
	IsFavorite    *bool  `json:"IsFavorite"`
	PlayMethod    string `json:"PlayMethod"`
}

func (api *mediaAPI) parseEmbyReport(w http.ResponseWriter, r *http.Request, user mediaUser) (embyPlaybackReport, int64, bool) {
	var input embyPlaybackReport
	if !decodeJSON(w, r, &input) {
		return input, 0, false
	}
	id, err := strconv.ParseInt(input.ItemID, 10, 64)
	if err != nil || id <= 0 || input.PositionTicks < 0 || input.PositionTicks > 365*24*60*60*10_000_000 || input.PlaySessionID == "" || len(input.PlaySessionID) > 128 || (input.UserID != "" && input.UserID != strconv.FormatInt(user.ID, 10)) {
		writeError(w, 400, "invalid_playback_report")
		return input, 0, false
	}
	return input, id, true
}
func (api *mediaAPI) embyPlaying(w http.ResponseWriter, r *http.Request, user mediaUser) {
	input, itemID, ok := api.parseEmbyReport(w, r, user)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	token, _ := requestToken(r)
	hash := sha256.Sum256([]byte(token))
	if _, err := api.loadEmbyItem(ctx, user, itemID); errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "item_not_found")
		return
	} else if catalogError(w, err) {
		return
	}
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	started := false
	var previous *time.Time
	var sessionHash []byte
	var sessionState string
	err = tx.QueryRow(ctx, `SELECT started_at,auth_hash,state FROM panelio_media.playback_sessions WHERE id=$1 AND server_id=$2 AND user_id=$3 AND item_id=$4 FOR UPDATE`, input.PlaySessionID, api.serverID, user.ID, itemID).Scan(&previous, &sessionHash, &sessionState)
	if err == nil {
		if !bytes.Equal(sessionHash, hash[:]) || sessionState == "stopped" {
			writeError(w, 404, "playback_session_not_found")
			return
		}
		started = previous == nil
		_, err = tx.Exec(ctx, `UPDATE panelio_media.playback_sessions SET state='playing',position_ms=$5,started_at=coalesce(started_at,clock_timestamp()),last_seen_at=clock_timestamp(),completed=false WHERE id=$1 AND server_id=$2 AND user_id=$3 AND item_id=$4`, input.PlaySessionID, api.serverID, user.ID, itemID, input.PositionTicks/10000)
	} else if errors.Is(err, pgx.ErrNoRows) {
		started = true
		deviceID := safeLogText(r.Header.Get("X-Emby-Device-Id"), 128)
		device := safeLogText(r.Header.Get("X-Emby-Device-Name"), 128)
		client := safeLogText(r.Header.Get("X-Emby-Client"), 128)
		var tag pgconn.CommandTag
		tag, err = tx.Exec(ctx, `INSERT INTO panelio_media.playback_sessions(id,server_id,user_id,item_id,auth_hash,device_id,client,device,line_key,state,position_ms,started_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'playing',$10,clock_timestamp()) ON CONFLICT(id) DO NOTHING`, input.PlaySessionID, api.serverID, user.ID, itemID, hash[:], deviceID, client, device, api.requestLine(r), input.PositionTicks/10000)
		if err == nil && tag.RowsAffected() != 1 {
			writeError(w, 404, "playback_session_not_found")
			return
		}
	}
	if err != nil {
		catalogError(w, err)
		return
	}
	if err = tx.Commit(ctx); catalogError(w, err) {
		return
	}
	if err = api.saveEmbyProgress(ctx, user.ID, itemID, input.PositionTicks/10000, false, input.IsFavorite, -1, started); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			catalogError(w, err)
			return
		}
	}
	w.WriteHeader(204)
}
func (api *mediaAPI) embyProgress(w http.ResponseWriter, r *http.Request, user mediaUser) {
	input, itemID, ok := api.parseEmbyReport(w, r, user)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	state := "playing"
	if input.IsPaused {
		state = "paused"
	}
	token, _ := requestToken(r)
	hash := sha256.Sum256([]byte(token))
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.playback_sessions SET state=$5,position_ms=$6,last_seen_at=clock_timestamp() WHERE id=$1 AND server_id=$2 AND user_id=$3 AND item_id=$4 AND state<>'stopped' AND auth_hash=$7`, input.PlaySessionID, api.serverID, user.ID, itemID, state, input.PositionTicks/10000, hash[:])
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, 404, "playback_session_not_found")
		return
	}
	if err = api.saveEmbyProgress(ctx, user.ID, itemID, input.PositionTicks/10000, false, input.IsFavorite, -1, false); err != nil {
		catalogError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (api *mediaAPI) embyStopped(w http.ResponseWriter, r *http.Request, user mediaUser) {
	input, itemID, ok := api.parseEmbyReport(w, r, user)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	token, _ := requestToken(r)
	hash := sha256.Sum256([]byte(token))
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.playback_sessions SET state='stopped',position_ms=$5,last_seen_at=clock_timestamp(),stopped_at=clock_timestamp(),completed=$6 WHERE id=$1 AND server_id=$2 AND user_id=$3 AND item_id=$4 AND auth_hash=$7`, input.PlaySessionID, api.serverID, user.ID, itemID, input.PositionTicks/10000, input.Played, hash[:])
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, 404, "playback_session_not_found")
		return
	}
	if err = api.saveEmbyProgress(ctx, user.ID, itemID, input.PositionTicks/10000, input.Played, input.IsFavorite, -1, false); err != nil {
		catalogError(w, err)
		return
	}
	w.WriteHeader(204)
}
func (api *mediaAPI) saveEmbyProgress(ctx context.Context, userID, itemID, position int64, played bool, favorite *bool, playCount int, increment bool) error {
	var exists bool
	if err := api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.items WHERE server_id=$1 AND id=$2 AND available)`, api.serverID, itemID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return pgx.ErrNoRows
	}
	_, err := api.db.Exec(ctx, `INSERT INTO panelio_media.progress(server_id,user_id,item_id,position_ms,finished,revision,play_count,last_played_at,is_favorite) VALUES($1,$2,$3,$4,$5,1,$6,CASE WHEN $7 THEN clock_timestamp() ELSE NULL END,coalesce($8,false))
	ON CONFLICT(server_id,user_id,item_id) DO UPDATE SET position_ms=EXCLUDED.position_ms,finished=EXCLUDED.finished,revision=progress.revision+1,play_count=CASE WHEN $7 THEN progress.play_count+1 WHEN $6>=0 THEN $6 ELSE progress.play_count END,last_played_at=CASE WHEN $7 THEN clock_timestamp() ELSE progress.last_played_at END,is_favorite=coalesce($8,progress.is_favorite),updated_at=clock_timestamp()`, api.serverID, userID, itemID, position, played, max(playCount, 0), increment, favorite)
	return err
}
func (api *mediaAPI) embySessions(w http.ResponseWriter, r *http.Request, user mediaUser) {
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT p.id,p.user_id,u.username,p.item_id,i.title,p.state,p.position_ms,p.started_at,p.last_seen_at,p.client,p.device,p.line_key
	FROM panelio_media.playback_sessions p JOIN panelio_media.users u ON u.server_id=p.server_id AND u.id=p.user_id JOIN panelio_media.items i ON i.server_id=p.server_id AND i.id=p.item_id
	WHERE p.server_id=$1 AND p.state IN('playing','paused') AND p.last_seen_at>clock_timestamp()-interval '45 seconds' AND ($2::boolean OR p.user_id=$3) ORDER BY p.started_at DESC LIMIT 200`, api.serverID, user.IsAdmin, user.ID)
	if catalogError(w, err) {
		return
	}
	sessions := []map[string]any{}
	for rows.Next() {
		var id, username, title, state, client, device, line string
		var userID, itemID int64
		var position int64
		var started, last time.Time
		if err = rows.Scan(&id, &userID, &username, &itemID, &title, &state, &position, &started, &last, &client, &device, &line); err != nil {
			break
		}
		sessions = append(sessions, map[string]any{"Id": id, "UserId": strconv.FormatInt(userID, 10), "UserName": username, "Client": client, "DeviceName": device, "DeviceId": "", "NowPlayingItem": map[string]any{"Id": strconv.FormatInt(itemID, 10), "Name": title, "Type": "Movie"}, "PlayState": map[string]any{"PositionTicks": position * 10000, "IsPaused": state == "paused", "CanSeek": true}, "PlayMethod": "DirectStream", "LineKey": line, "LastActivityDate": last, "StartTimeTicks": embyTicks(&started)})
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, sessions)
}
func (api *mediaAPI) embyCapabilities(w http.ResponseWriter, r *http.Request, user mediaUser) {
	body := http.MaxBytesReader(w, r.Body, 32768)
	var capabilities map[string]any
	if json.NewDecoder(body).Decode(&capabilities) != nil || len(capabilities) > 64 {
		writeError(w, 400, "invalid_emby_capabilities")
		return
	}
	data, _ := json.Marshal(capabilities)
	token, _ := requestToken(r)
	sum := sha256.Sum256([]byte(token))
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.emby_connections SET capabilities=$3,last_seen_at=clock_timestamp() WHERE server_id=$1 AND token_hash=$2`, api.serverID, sum[:], data)
	if catalogError(w, err) {
		return
	}
	w.WriteHeader(204)
}

func (api *mediaAPI) embyImage(w http.ResponseWriter, r *http.Request, user mediaUser) {
	if api.embyLibraryImage(w, r, user) {
		return
	}
	id, err := embyItemID(r)
	if err != nil {
		writeError(w, 404, "item_not_found")
		return
	}
	item, err := api.loadEmbyItem(r.Context(), user, id)
	if catalogError(w, err) {
		return
	}
	if item.poster == "" {
		writeError(w, 404, "image_unavailable")
		return
	}
	api.serveTMDBImage(w, r, "w500", item.poster)
}
