package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"log"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

type observationKey struct{}

var errStreamLimit = errors.New("stream concurrency limit reached")

type httpObservation struct {
	LineKey  string
	UserID   int64
	ItemID   int64
	Username string
	StreamID string
	Sent     atomic.Int64
}

type measuredWriter struct {
	http.ResponseWriter
	status int
	trace  *httpObservation
}

func (w *measuredWriter) WriteHeader(status int) {
	if status >= 100 && status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status != 0 {
		return
	}
	w.status = status
	if status >= 400 {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *measuredWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(data)
	w.trace.Sent.Add(int64(n))
	return n, err
}

func (w *measuredWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func randomID() string {
	var data [16]byte
	_, _ = rand.Read(data[:])
	return hex.EncodeToString(data[:])
}

func safeLogText(value string, maxBytes int) string {
	var text strings.Builder
	for _, r := range value {
		if unicode.IsControl(r) {
			continue
		}
		if text.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		text.WriteRune(r)
	}
	return text.String()
}

func clientName(r *http.Request) string {
	value := safeLogText(r.UserAgent(), 160)
	lower := strings.ToLower(value)
	if strings.Contains(lower, "://") || strings.Contains(lower, "token=") ||
		strings.Contains(lower, "password") || strings.Contains(lower, "authorization") {
		return "已过滤客户端标识"
	}
	return value
}

func requestObservation(r *http.Request) *httpObservation {
	trace, _ := r.Context().Value(observationKey{}).(*httpObservation)
	return trace
}

func (api *mediaAPI) observeHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := ""
		if (r.URL.Path == "/api/v1/auth/login" || strings.EqualFold(r.URL.Path, "/Users/AuthenticateByName") || strings.EqualFold(r.URL.Path, "/emby/Users/AuthenticateByName")) && r.Method == http.MethodPost {
			kind = "login"
		}
		if (strings.HasPrefix(r.URL.Path, "/api/v1/items/") || strings.HasPrefix(r.URL.Path, "/api/v1/strm/")) && strings.HasSuffix(r.URL.Path, "/stream") {
			kind = "stream"
		}
		if (strings.HasPrefix(strings.ToLower(r.URL.Path), "/videos/") && strings.HasSuffix(strings.ToLower(r.URL.Path), "/stream") || strings.HasPrefix(strings.ToLower(r.URL.Path), "/items/") && strings.HasSuffix(strings.ToLower(r.URL.Path), "/download")) && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			kind = "stream"
		}
		trace := &httpObservation{}
		r = r.WithContext(context.WithValue(r.Context(), observationKey{}, trace))
		writer := &measuredWriter{ResponseWriter: w, trace: trace}
		started := time.Now()
		next.ServeHTTP(writer, r)
		if kind != "" {
			status := writer.status
			if status == 0 {
				status = http.StatusOK
			}
			api.recordHTTP(r, trace, kind, status, time.Since(started))
		}
	})
}

func (api *mediaAPI) recordHTTP(r *http.Request, trace *httpObservation, kind string, status int, elapsed time.Duration) {
	if api.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		log.Printf("HTTP event persistence unavailable server_id=%d kind=%s status=%d", api.serverID, kind, status)
		return
	}
	defer tx.Rollback(ctx)
	var userID, itemID *int64
	if trace.UserID > 0 {
		userID = &trace.UserID
	}
	if trace.ItemID > 0 {
		itemID = &trace.ItemID
	}
	host, _, _ := net.SplitHostPort(api.requestAddress(r))
	ip := net.ParseIP(host)
	var address *string
	if ip != nil {
		text := ip.String()
		address = &text
	}
	sent := int64(0)
	if kind == "stream" && r.Method == http.MethodGet &&
		(status == http.StatusOK || status == http.StatusPartialContent) {
		sent = trace.Sent.Load()
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.http_events
		(server_id, user_id, username, line_key, event_type, status_code, sent_bytes,
		duration_ms, remote_ip, received_host, client, item_id, node_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::inet,$10,$11,$12,$13)`,
		api.serverID, userID, trace.Username, api.requestLine(r), kind, status, sent,
		elapsed.Milliseconds(), address, safeLogText(r.Host, 253), clientName(r), itemID, api.nodeKey)
	if err == nil && trace.StreamID != "" {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.live_streams SET
			sent_bytes=$3, last_seen_at=clock_timestamp(), finished_at=clock_timestamp()
			WHERE server_id=$1 AND id=$2`, api.serverID, trace.StreamID, sent)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		// Headers, tokens, query strings and credentials never enter fallback logs.
		log.Printf("HTTP event persistence failed server_id=%d kind=%s status=%d bytes=%d",
			api.serverID, kind, status, sent)
	}
	if status >= 400 {
		api.recordSystemLog(context.Background(), "warning", kind, "request_rejected")
	}
}

func (api *mediaAPI) beginStream(r *http.Request, user mediaUser, itemID int64) (func(), error) {
	trace := requestObservation(r)
	if trace == nil || r.Method != http.MethodGet {
		return func() {}, nil
	}
	trace.ItemID = itemID
	trace.StreamID = randomID()
	ctx, cancel := databaseContext(r.Context())
	tx, err := api.db.Begin(ctx)
	defer cancel()
	if err != nil {
		cancel()
		return nil, errors.New("could not start stream accounting")
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1,$2)`, int32(api.serverID%2147483647), int32(user.ID%2147483647))
	config := accessSettings{}
	var data []byte
	if err == nil {
		readErr := tx.QueryRow(ctx, `SELECT data FROM panelio_media.module_settings WHERE server_id=$1 AND module='access'`, api.serverID).Scan(&data)
		if readErr == nil {
			err = json.Unmarshal(data, &config)
		} else if !errors.Is(readErr, pgx.ErrNoRows) {
			err = readErr
		}
	}
	if err == nil && !user.IsAdmin {
		var override *int
		err = tx.QueryRow(ctx, `SELECT max_concurrent FROM panelio_media.users WHERE server_id=$1 AND id=$2`, api.serverID, user.ID).Scan(&override)
		if override != nil {
			config.MaxConcurrent = *override
		}
	}
	if err == nil && !user.IsAdmin && config.MaxConcurrent > 0 {
		var active int
		err = tx.QueryRow(ctx, `SELECT count(*) FROM panelio_media.live_streams WHERE server_id=$1 AND user_id=$2 AND finished_at IS NULL AND last_seen_at>clock_timestamp()-interval '10 seconds'`, api.serverID, user.ID).Scan(&active)
		if err == nil && active >= config.MaxConcurrent {
			trace.StreamID = ""
			return nil, errStreamLimit
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.live_streams
		(id,server_id,user_id,item_id,line_key,node_key,client)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, trace.StreamID, api.serverID, user.ID, itemID,
			api.requestLine(r), api.nodeKey, clientName(r))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	cancel()
	if err != nil {
		trace.StreamID = ""
		return nil, errors.New("could not start stream accounting")
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				updateCtx, stopUpdate := context.WithTimeout(r.Context(), time.Second)
				_, _ = api.db.Exec(updateCtx, `UPDATE panelio_media.live_streams SET
					sent_bytes=$3,last_seen_at=clock_timestamp()
					WHERE server_id=$1 AND id=$2 AND finished_at IS NULL`,
					api.serverID, trace.StreamID, trace.Sent.Load())
				stopUpdate()
			}
		}
	}()
	return func() { close(stop); <-done }, nil
}

func (api *mediaAPI) listHTTPEvents(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != "login" && kind != "stream" {
		writeError(w, http.StatusBadRequest, "invalid_event_kind")
		return
	}
	outcome := r.URL.Query().Get("outcome")
	if outcome != "" && outcome != "success" && outcome != "failure" {
		writeError(w, http.StatusBadRequest, "invalid_outcome")
		return
	}
	var userID int64
	if value := r.URL.Query().Get("user_id"); value != "" {
		var err error
		userID, err = strconv.ParseInt(value, 10, 64)
		if err != nil || userID <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_event_filter")
			return
		}
	}
	line := r.URL.Query().Get("line_key")
	if line != "" && !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`).MatchString(line) {
		writeError(w, http.StatusBadRequest, "invalid_event_filter")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT id,username,line_key,event_type,status_code,
		sent_bytes,duration_ms,coalesce(host(remote_ip),''),received_host,client,created_at
		FROM panelio_media.http_events WHERE server_id=$1
		AND ($2='' OR event_type=$2)
		AND ($3='' OR ($3='success' AND status_code<400) OR ($3='failure' AND status_code>=400))
		AND ($6::bigint=0 OR user_id=$6) AND ($7='' OR line_key=$7)
		ORDER BY id DESC LIMIT $4 OFFSET $5`, api.serverID, kind, outcome, limit, offset, userID, line)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	defer rows.Close()
	type event struct {
		ID       int64     `json:"id"`
		Username string    `json:"username"`
		Line     string    `json:"line_key"`
		Kind     string    `json:"kind"`
		Status   int       `json:"status_code"`
		Bytes    int64     `json:"sent_bytes"`
		Duration int64     `json:"duration_ms"`
		Address  string    `json:"remote_ip"`
		Host     string    `json:"received_host"`
		Client   string    `json:"client"`
		Created  time.Time `json:"created_at"`
	}
	events := make([]event, 0)
	for rows.Next() {
		var item event
		if err := rows.Scan(&item.ID, &item.Username, &item.Line, &item.Kind, &item.Status, &item.Bytes,
			&item.Duration, &item.Address, &item.Host, &item.Client, &item.Created); err != nil {
			writeError(w, http.StatusInternalServerError, "event_read_failed")
			return
		}
		events = append(events, item)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "limit": limit, "offset": offset})
}
