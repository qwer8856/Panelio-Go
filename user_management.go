package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const accountViewSQL = `SELECT u.id,u.server_id,u.username,u.is_admin,u.disabled,u.valid_until,
 u.created_at,u.updated_at,u.revision,u.note,u.tags,u.max_concurrent,u.line_policy,u.allowed_lines,u.allow_download,
 coalesce(playback.play_count,0)::bigint AS play_count,coalesce(playback.live_count,0)::bigint AS player_live_count,
 coalesce(libraries.count,0)::bigint AS library_count,
 coalesce(usage.bytes,0)::bigint AS sent_bytes,coalesce(usage.requests,0)::bigint AS requests,
 coalesce(recent.line_key,'') AS last_login_line,recent.created_at AS last_login_at,
 coalesce(live.count,0)::bigint AS live_count,activity.last_seen_at
 FROM panelio_media.users u
 LEFT JOIN LATERAL(SELECT sum(sent_bytes) bytes,count(*) FILTER(WHERE sent_bytes>0) requests
 FROM panelio_media.http_events WHERE server_id=u.server_id AND user_id=u.id AND event_type='stream'
 AND created_at>=clock_timestamp()-interval '30 days') usage ON true
 LEFT JOIN LATERAL(SELECT line_key,created_at FROM panelio_media.http_events WHERE server_id=u.server_id AND user_id=u.id
 AND event_type='login' AND status_code<400 ORDER BY id DESC LIMIT 1) recent ON true
 LEFT JOIN LATERAL(SELECT count(*) FROM panelio_media.live_streams WHERE server_id=u.server_id AND user_id=u.id
 AND finished_at IS NULL AND last_seen_at>clock_timestamp()-interval '10 seconds') live ON true
 LEFT JOIN LATERAL(SELECT max(created_at) AS last_seen_at FROM panelio_media.http_events WHERE server_id=u.server_id AND user_id=u.id) activity ON true
 LEFT JOIN LATERAL(SELECT sum(p.play_count)::bigint AS play_count,count(*) FILTER(WHERE p.item_id IN(SELECT ps.item_id FROM panelio_media.playback_sessions ps WHERE ps.server_id=u.server_id AND ps.user_id=u.id AND ps.state IN('playing','paused') AND ps.last_seen_at>clock_timestamp()-interval '45 seconds'))::bigint AS live_count FROM panelio_media.progress p WHERE p.server_id=u.server_id AND p.user_id=u.id) playback ON true
 LEFT JOIN LATERAL(SELECT count(DISTINCT s.library_id)::bigint AS count FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=u.server_id AND s.enabled AND l.enabled) libraries ON true
 WHERE u.server_id=$1`

func (api *mediaAPI) registerUserManagementRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/users/{id}", api.protect(true, api.userDetails))
	mux.HandleFunc("GET /api/v1/admin/users/{id}/activity", api.protect(true, api.userActivity))
	mux.HandleFunc("POST /api/v1/admin/users", api.protect(true, api.createManagedUser))
	mux.HandleFunc("PUT /api/v1/admin/users/{id}/profile", api.protect(true, api.configureManagedUser))
	mux.HandleFunc("POST /api/v1/admin/users/bulk-status", api.protect(true, api.bulkUserStatus))
}
func userPageParameters(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	limit, offset := 50, 0
	var err error
	if s := r.URL.Query().Get("limit"); s != "" {
		limit, err = strconv.Atoi(s)
		if err != nil || limit < 1 || limit > 500 {
			writeError(w, 400, "invalid_limit")
			return 0, 0, false
		}
	}
	if s := r.URL.Query().Get("offset"); s != "" {
		offset, err = strconv.Atoi(s)
		if err != nil || offset < 0 || offset > 1000000 {
			writeError(w, 400, "invalid_offset")
			return 0, 0, false
		}
	}
	return limit, offset, true
}
func (api *mediaAPI) listManagedUsers(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := userPageParameters(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	search, status, expiry, usage, registration := q.Get("q"), q.Get("status"), q.Get("expiry"), q.Get("usage"), q.Get("created")
	if len(search) > 128 || !allowedFilter(status, "", "online", "offline", "enabled", "disabled", "admin") || !allowedFilter(expiry, "", "expired", "expiring", "permanent") || !allowedFilter(usage, "", "heavy", "medium", "none", "silent") || !allowedFilter(registration, "", "today", "week", "older") {
		writeError(w, 400, "invalid_user_filter")
		return
	}
	sortColumn := map[string]string{"": "id", "username": "username", "status": "disabled", "traffic": "sent_bytes", "online": "live_count", "expiry": "valid_until", "created": "created_at"}[q.Get("sort")]
	direction := strings.ToUpper(q.Get("direction"))
	if direction == "" {
		direction = "DESC"
	}
	if sortColumn == "" || (direction != "ASC" && direction != "DESC") {
		writeError(w, 400, "invalid_user_filter")
		return
	}
	filter := ` WHERE ($2='' OR position(lower($2) in lower(username))>0 OR position($2 in id::text)>0 OR position(lower($2) in lower(note))>0 OR $2=ANY(tags))
 AND ($3='' OR ($3='online' AND live_count>0) OR ($3='offline' AND live_count=0) OR ($3='enabled' AND NOT disabled) OR ($3='disabled' AND disabled) OR ($3='admin' AND is_admin))
 AND ($4='' OR ($4='expired' AND valid_until<=clock_timestamp()) OR ($4='expiring' AND valid_until>clock_timestamp() AND valid_until<=clock_timestamp()+interval '14 days') OR ($4='permanent' AND valid_until IS NULL))
 AND ($5='' OR ($5='heavy' AND sent_bytes>=107374182400) OR ($5='medium' AND sent_bytes>=1073741824 AND sent_bytes<107374182400) OR ($5 IN ('none','silent') AND sent_bytes=0))
 AND ($6='' OR ($6='today' AND created_at>=(date_trunc('day',clock_timestamp() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'))
 OR ($6='week' AND created_at>=clock_timestamp()-interval '7 days') OR ($6='older' AND created_at<clock_timestamp()-interval '30 days'))`
	args := []any{api.serverID, search, status, expiry, usage, registration}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var total int64
	if err := api.db.QueryRow(ctx, `WITH accounts AS (`+accountViewSQL+`) SELECT count(*) FROM accounts`+filter, args...).Scan(&total); catalogError(w, err) {
		return
	}
	args = append(args, limit, offset)
	rows, err := api.db.Query(ctx, `WITH accounts AS (`+accountViewSQL+`) SELECT * FROM accounts`+filter+` ORDER BY `+sortColumn+` `+direction+` NULLS LAST,id DESC LIMIT $7 OFFSET $8`, args...)
	if catalogError(w, err) {
		return
	}
	users, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	rows, err = api.db.Query(ctx, `SELECT u.id,u.username,coalesce(sum(e.sent_bytes),0)::bigint AS sent_bytes FROM panelio_media.users u
 LEFT JOIN panelio_media.http_events e ON e.server_id=u.server_id AND e.user_id=u.id AND e.event_type='stream' AND e.created_at>=clock_timestamp()-interval '30 days'
 WHERE u.server_id=$1 GROUP BY u.id,u.username ORDER BY sent_bytes DESC,u.id LIMIT 10`, api.serverID)
	if catalogError(w, err) {
		return
	}
	top, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	policy := accessSettings{}
	if _, err = api.readModule(ctx, "access", &policy); catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"users": users, "total": total, "limit": limit, "offset": offset, "top_users": top, "default_max_concurrent": policy.MaxConcurrent})
}
func allowedFilter(value string, allowed ...string) bool {
	for _, s := range allowed {
		if s == value {
			return true
		}
	}
	return false
}

func (api *mediaAPI) userDetails(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, accountViewSQL+` AND u.id=$2`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	accounts, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	if len(accounts) != 1 {
		writeError(w, 404, "user_not_found")
		return
	}
	writeJSON(w, 200, map[string]any{"user": accounts[0]})
}
func (api *mediaAPI) userActivity(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var present bool
	if err := api.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.users WHERE server_id=$1 AND id=$2)`, api.serverID, id).Scan(&present); catalogError(w, err) {
		return
	}
	if !present {
		writeError(w, 404, "user_not_found")
		return
	}
	queries := map[string]string{
		"history": `SELECT p.item_id,i.title,p.position_ms,p.finished,p.updated_at,p.play_count,p.last_played_at FROM panelio_media.progress p JOIN panelio_media.items i ON i.server_id=p.server_id AND i.id=p.item_id WHERE p.server_id=$1 AND p.user_id=$2 ORDER BY coalesce(p.last_played_at,p.updated_at) DESC LIMIT 50`,
		"live":    `SELECT p.id,p.item_id,i.title,p.line_key,p.client,0::bigint AS sent_bytes,p.started_at,p.last_seen_at,p.state,p.device FROM panelio_media.playback_sessions p JOIN panelio_media.items i ON i.server_id=p.server_id AND i.id=p.item_id WHERE p.server_id=$1 AND p.user_id=$2 AND p.state IN('playing','paused') AND p.last_seen_at>clock_timestamp()-interval '45 seconds' UNION ALL SELECT l.id,l.item_id,i.title,l.line_key,l.client,l.sent_bytes,l.started_at,l.last_seen_at,'streaming'::text,''::text FROM panelio_media.live_streams l JOIN panelio_media.items i ON i.server_id=l.server_id AND i.id=l.item_id WHERE l.server_id=$1 AND l.user_id=$2 AND l.finished_at IS NULL AND l.last_seen_at>clock_timestamp()-interval '10 seconds' ORDER BY started_at DESC LIMIT 50`,
		"traffic": `SELECT line_key,sum(sent_bytes)::bigint AS sent_bytes,count(*) FILTER(WHERE sent_bytes>0)::bigint AS requests FROM panelio_media.http_events WHERE server_id=$1 AND user_id=$2 AND event_type='stream' AND created_at>=clock_timestamp()-interval '30 days' GROUP BY line_key ORDER BY sent_bytes DESC`,
		"events":  `SELECT id,event_type,status_code,line_key,client,sent_bytes,created_at FROM panelio_media.http_events WHERE server_id=$1 AND user_id=$2 ORDER BY id DESC LIMIT 50`,
	}
	kind := r.URL.Query().Get("tab")
	sql, exists := queries[kind]
	if !exists {
		writeError(w, 400, "invalid_user_tab")
		return
	}
	rows, err := api.db.Query(ctx, sql, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"items": items})
	}
}

type managedUserInput struct {
	Username      string     `json:"username"`
	Password      string     `json:"password"`
	Revision      *int64     `json:"revision"`
	Disabled      bool       `json:"disabled"`
	IsAdmin       bool       `json:"is_admin"`
	ValidUntil    *time.Time `json:"valid_until"`
	Note          string     `json:"note"`
	Tags          []string   `json:"tags"`
	MaxConcurrent *int       `json:"max_concurrent"`
	LinePolicy    string     `json:"line_policy"`
	AllowedLines  []string   `json:"allowed_lines"`
	AllowDownload bool       `json:"allow_download"`
}

func validManagedUser(input managedUserInput, creating bool) bool {
	if creating && !validLabel(input.Username) {
		return false
	}
	if (creating || input.Password != "") && (len(input.Password) < 12 || len(input.Password) > 72) {
		return false
	}
	if len(input.Note) > 2000 || strings.ContainsRune(input.Note, 0) || len(input.Tags) > 20 || len(input.AllowedLines) > 100 {
		return false
	}
	for _, tag := range input.Tags {
		if !validLabel(tag) || len(tag) > 64 {
			return false
		}
	}
	if input.MaxConcurrent != nil && (*input.MaxConcurrent < 0 || *input.MaxConcurrent > 100) {
		return false
	}
	if !allowedFilter(input.LinePolicy, "all", "selected", "none") {
		return false
	}
	if input.LinePolicy == "selected" && len(input.AllowedLines) == 0 {
		return false
	}
	for _, line := range input.AllowedLines {
		if len(line) > 64 || strings.ContainsFunc(line, unicode.IsControl) {
			return false
		}
	}
	return true
}
func (api *mediaAPI) validateUserLines(ctx context.Context, tx pgx.Tx, input managedUserInput) bool {
	for _, line := range input.AllowedLines {
		if line == api.lineKey {
			continue
		}
		var found bool
		if tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.playback_entries WHERE server_id=$1 AND line_key=$2 AND purpose='entry' AND deleted_at IS NULL)`, api.serverID, line).Scan(&found) != nil || !found {
			return false
		}
	}
	return true
}
func (api *mediaAPI) createManagedUser(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input managedUserInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.LinePolicy == "" {
		input.LinePolicy = "all"
	}
	if !validManagedUser(input, true) {
		writeError(w, 400, "invalid_user_profile")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	input.Password = ""
	if catalogError(w, err) {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	if !api.validateUserLines(ctx, tx, input) {
		writeError(w, 400, "invalid_user_lines")
		return
	}
	if input.Tags == nil {
		input.Tags = []string{}
	}
	if input.AllowedLines == nil {
		input.AllowedLines = []string{}
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.users(server_id,username,password_hash,is_admin,disabled,valid_until,note,tags,max_concurrent,line_policy,allowed_lines,allow_download,updated_at)
	 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,clock_timestamp()) RETURNING id`, api.serverID, input.Username, hash, input.IsAdmin, input.Disabled, input.ValidUntil, input.Note, input.Tags, input.MaxConcurrent, input.LinePolicy, input.AllowedLines, input.AllowDownload).Scan(&id)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "account_created")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 201, map[string]any{"id": id})
	}
}
func (api *mediaAPI) configureManagedUser(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input managedUserInput
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Revision == nil || !validManagedUser(input, false) {
		writeError(w, 400, "invalid_user_profile")
		return
	}
	var hash []byte
	var err error
	if input.Password != "" {
		hash, err = bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		input.Password = ""
		if catalogError(w, err) {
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
	var revision int64
	var admin bool
	err = tx.QueryRow(ctx, `SELECT revision,is_admin FROM panelio_media.users WHERE server_id=$1 AND id=$2 FOR UPDATE`, api.serverID, id).Scan(&revision, &admin)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "user_not_found")
		return
	}
	if catalogError(w, err) {
		return
	}
	if revision != *input.Revision {
		writeError(w, 409, "user_profile_conflict")
		return
	}
	if admin && (input.Disabled || !input.IsAdmin || input.ValidUntil != nil) {
		writeError(w, 403, "admin_account_protected")
		return
	}
	if !api.validateUserLines(ctx, tx, input) {
		writeError(w, 400, "invalid_user_lines")
		return
	}
	if input.Tags == nil {
		input.Tags = []string{}
	}
	if input.AllowedLines == nil {
		input.AllowedLines = []string{}
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.users SET disabled=$3,is_admin=$4,valid_until=$5,note=$6,tags=$7,max_concurrent=$8,line_policy=$9,allowed_lines=$10,
	 allow_download=$11,password_hash=coalesce($12,password_hash),updated_at=clock_timestamp(),revision=revision+1 WHERE server_id=$1 AND id=$2`, api.serverID, id, input.Disabled, input.IsAdmin, input.ValidUntil, input.Note, input.Tags, input.MaxConcurrent, input.LinePolicy, input.AllowedLines, input.AllowDownload, hash)
	if err == nil && (input.Disabled || hash != nil) {
		_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sessions WHERE server_id=$1 AND user_id=$2`, api.serverID, id)
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "account_configured")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"revision": revision + 1})
	}
}
func (api *mediaAPI) bulkUserStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		IDs      []int64 `json:"ids"`
		Disabled bool    `json:"disabled"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || len(input.IDs) > 200 {
		writeError(w, 400, "invalid_user_selection")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT id,is_admin FROM panelio_media.users WHERE server_id=$1 AND id=ANY($2::bigint[]) ORDER BY id FOR UPDATE`, api.serverID, input.IDs)
	if catalogError(w, err) {
		return
	}
	ids := []int64{}
	protected := 0
	for rows.Next() {
		var id int64
		var admin bool
		if err = rows.Scan(&id, &admin); err != nil {
			rows.Close()
			catalogError(w, err)
			return
		}
		if admin {
			protected++
		} else {
			ids = append(ids, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if catalogError(w, err) {
		return
	}
	action := "account_enabled"
	if input.Disabled {
		action = "account_disabled"
	}
	for _, id := range ids {
		if _, err = tx.Exec(ctx, `UPDATE panelio_media.users SET disabled=$3,revision=revision+1,updated_at=clock_timestamp() WHERE server_id=$1 AND id=$2`, api.serverID, id, input.Disabled); err != nil {
			break
		}
		if input.Disabled {
			_, err = tx.Exec(ctx, `DELETE FROM panelio_media.sessions WHERE server_id=$1 AND user_id=$2`, api.serverID, id)
		}
		if err == nil {
			err = catalogAudit(ctx, tx, api.serverID, user.ID, id, action)
		}
		if err != nil {
			break
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"changed": len(ids), "protected": protected})
	}
}
