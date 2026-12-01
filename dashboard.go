package main

import (
	"net/http"
	"time"
)

type trendPoint struct {
	At       time.Time `json:"at"`
	Requests int64     `json:"requests"`
	Bytes    int64     `json:"bytes"`
	Users    int64     `json:"users"`
}

type nodeSummary struct {
	Key      string    `json:"key"`
	Name     string    `json:"name"`
	Line     string    `json:"line_key"`
	LastSeen time.Time `json:"last_seen_at"`
	Online   bool      `json:"online"`
	Bytes    int64     `json:"sent_bytes"`
	Requests int64     `json:"requests"`
}

type liveSummary struct {
	User    string    `json:"username"`
	Title   string    `json:"title"`
	Line    string    `json:"line_key"`
	Client  string    `json:"client"`
	Bytes   int64     `json:"sent_bytes"`
	Started time.Time `json:"started_at"`
}

type popularity struct {
	Name     string `json:"name"`
	Requests int64  `json:"requests"`
	Bytes    int64  `json:"sent_bytes"`
	Users    int64  `json:"users"`
}

func dashboardWindow(value string, now time.Time) (time.Time, time.Duration, int, string, bool) {
	zone, _ := time.LoadLocation("Asia/Shanghai")
	local := now.In(zone)
	switch value {
	case "24h":
		return local.Truncate(time.Hour).Add(-23 * time.Hour), time.Hour, 24, "hour", true
	case "7d", "30d":
		days := 7
		if value == "30d" {
			days = 30
		}
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone).AddDate(0, 0, -days+1)
		return start, 24 * time.Hour, days, "day", true
	default:
		return time.Time{}, 0, 0, "", false
	}
}

func (api *mediaAPI) dashboard(w http.ResponseWriter, r *http.Request, user mediaUser) {
	rangeName := r.URL.Query().Get("range")
	if rangeName == "" {
		rangeName = "7d"
	}
	now := time.Now().UTC()
	from, step, points, unit, ok := dashboardWindow(rangeName, now)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_time_range")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var itemCount, sourceBytes, userCount, enabled, disabled, expired, expiring, online, live int64
	var streamRequests, sentBytes, loginOK, loginFailure, failedTasks, pendingScans, taskCount, taskRunning, taskEnabled int64
	err := api.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM panelio_media.items WHERE server_id=$1 AND available),
		(SELECT coalesce(sum(size_bytes),0) FROM panelio_media.items WHERE server_id=$1 AND available),
		(SELECT count(*) FROM panelio_media.users WHERE server_id=$1),
		(SELECT count(*) FROM panelio_media.users WHERE server_id=$1 AND NOT disabled AND (valid_until IS NULL OR valid_until>clock_timestamp())),
		(SELECT count(*) FROM panelio_media.users WHERE server_id=$1 AND disabled),
		(SELECT count(*) FROM panelio_media.users WHERE server_id=$1 AND valid_until<=clock_timestamp()),
		(SELECT count(*) FROM panelio_media.users WHERE server_id=$1 AND NOT disabled AND valid_until>clock_timestamp() AND valid_until<=clock_timestamp()+interval '14 days'),
		(SELECT count(DISTINCT user_id) FROM panelio_media.live_streams WHERE server_id=$1 AND finished_at IS NULL AND last_seen_at>clock_timestamp()-interval '10 seconds'),
		(SELECT count(*) FROM panelio_media.live_streams WHERE server_id=$1 AND finished_at IS NULL AND last_seen_at>clock_timestamp()-interval '10 seconds'),
		(SELECT count(*) FROM panelio_media.http_events WHERE server_id=$1 AND event_type='stream' AND sent_bytes>0 AND created_at>=$2),
		(SELECT coalesce(sum(sent_bytes),0) FROM panelio_media.http_events WHERE server_id=$1 AND event_type='stream' AND created_at>=$2),
		(SELECT count(*) FROM panelio_media.http_events WHERE server_id=$1 AND event_type='login' AND status_code<400 AND created_at>=clock_timestamp()-interval '24 hours'),
		(SELECT count(*) FROM panelio_media.http_events WHERE server_id=$1 AND event_type='login' AND status_code>=400 AND created_at>=clock_timestamp()-interval '24 hours'),
		((SELECT count(*) FROM panelio_media.task_runs WHERE server_id=$1 AND status='failed' AND finished_at>=clock_timestamp()-interval '24 hours')+
		 (SELECT count(*) FROM panelio_media.catalog_jobs WHERE server_id=$1 AND status='failed' AND finished_at>=clock_timestamp()-interval '24 hours')),
		((SELECT count(*) FROM panelio_media.scan_jobs WHERE server_id=$1 AND status='pending')+
		 (SELECT count(*) FROM panelio_media.task_runs r JOIN panelio_media.task_definitions d ON d.server_id=r.server_id AND d.id=r.task_id
		  WHERE r.server_id=$1 AND d.task_key IN ('library.scan','library.incremental') AND r.status IN ('queued','running'))+
		 (SELECT count(*) FROM panelio_media.catalog_jobs WHERE server_id=$1 AND kind IN ('scan_full','scan_incremental') AND status IN ('queued','running'))),
		(SELECT count(*) FROM panelio_media.task_definitions WHERE server_id=$1),
		(SELECT count(*) FROM panelio_media.task_runs WHERE server_id=$1 AND status IN ('queued','running')),
		(SELECT count(*) FROM panelio_media.task_definitions WHERE server_id=$1 AND enabled)`,
		api.serverID, from).Scan(&itemCount, &sourceBytes, &userCount, &enabled, &disabled, &expired, &expiring,
		&online, &live, &streamRequests, &sentBytes, &loginOK, &loginFailure, &failedTasks, &pendingScans, &taskCount, &taskRunning, &taskEnabled)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	trend := make([]trendPoint, points)
	for index := range trend {
		trend[index].At = from.Add(time.Duration(index) * step).UTC()
	}
	rows, err := api.db.Query(ctx, `SELECT date_trunc($3,created_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai',
		count(*),coalesce(sum(sent_bytes),0),count(DISTINCT user_id)
		FROM panelio_media.http_events WHERE server_id=$1 AND event_type='stream' AND sent_bytes>0 AND created_at>=$2
		GROUP BY 1 ORDER BY 1`, api.serverID, from, unit)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	for rows.Next() {
		var point trendPoint
		if err := rows.Scan(&point.At, &point.Requests, &point.Bytes, &point.Users); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "trend_read_failed")
			return
		}
		index := int(point.At.Sub(from) / step)
		if index >= 0 && index < len(trend) {
			trend[index] = point
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}

	nodes := make([]nodeSummary, 0)
	rows, err = api.db.Query(ctx, `SELECT n.node_key,n.name,n.line_key,n.last_seen_at,
		n.last_seen_at>clock_timestamp()-interval '35 seconds',
		coalesce(e.bytes,0),coalesce(e.requests,0)
		FROM panelio_media.nodes n LEFT JOIN LATERAL(
			SELECT sum(sent_bytes) bytes,count(*) FILTER(WHERE sent_bytes>0) requests
			FROM panelio_media.http_events WHERE server_id=n.server_id AND node_key=n.node_key
			AND event_type='stream' AND created_at>=$2) e ON true
		WHERE n.server_id=$1 AND n.last_seen_at>clock_timestamp()-interval '1 day' ORDER BY n.last_seen_at DESC LIMIT 30`, api.serverID, from)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	for rows.Next() {
		var node nodeSummary
		if err := rows.Scan(&node.Key, &node.Name, &node.Line, &node.LastSeen, &node.Online, &node.Bytes, &node.Requests); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "node_read_failed")
			return
		}
		nodes = append(nodes, node)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}

	liveStreams := make([]liveSummary, 0)
	rows, err = api.db.Query(ctx, `SELECT u.username,i.title,s.line_key,s.client,s.sent_bytes,s.started_at
		FROM panelio_media.live_streams s JOIN panelio_media.users u ON u.server_id=s.server_id AND u.id=s.user_id
		JOIN panelio_media.items i ON i.server_id=s.server_id AND i.id=s.item_id
		WHERE s.server_id=$1 AND s.finished_at IS NULL AND s.last_seen_at>clock_timestamp()-interval '10 seconds'
		ORDER BY s.started_at DESC LIMIT 20`, api.serverID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	for rows.Next() {
		var stream liveSummary
		if err := rows.Scan(&stream.User, &stream.Title, &stream.Line, &stream.Client, &stream.Bytes, &stream.Started); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "stream_read_failed")
			return
		}
		liveStreams = append(liveStreams, stream)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}

	hot := make([]popularity, 0)
	rows, err = api.db.Query(ctx, `SELECT i.title,count(*),coalesce(sum(e.sent_bytes),0),count(DISTINCT e.user_id)
		FROM panelio_media.http_events e JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id
		WHERE e.server_id=$1 AND e.event_type='stream' AND e.sent_bytes>0 AND e.created_at>=$2
		GROUP BY i.id,i.title ORDER BY count(*) DESC,i.id LIMIT 5`, api.serverID, from)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	for rows.Next() {
		var item popularity
		if err := rows.Scan(&item.Name, &item.Requests, &item.Bytes, &item.Users); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "popularity_read_failed")
			return
		}
		hot = append(hot, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	clients := make([]popularity, 0)
	rows, err = api.db.Query(ctx, `SELECT client,count(*),coalesce(sum(sent_bytes),0),count(DISTINCT user_id)
		FROM panelio_media.http_events WHERE server_id=$1 AND event_type='stream' AND sent_bytes>0 AND created_at>=$2
		GROUP BY client ORDER BY count(*) DESC LIMIT 8`, api.serverID, from)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	for rows.Next() {
		var client popularity
		if err := rows.Scan(&client.Name, &client.Requests, &client.Bytes, &client.Users); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "client_read_failed")
			return
		}
		clients = append(clients, client)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	config, _, err := api.systemConfig(ctx)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"brand":     config.Brand,
		"server_id": api.serverID, "range": rangeName, "updated_at": now,
		"counters": map[string]any{"item_count": itemCount, "source_size_bytes": sourceBytes, "user_count": userCount,
			"active_users": enabled, "enabled_users": userCount - disabled, "disabled_users": disabled, "expired_users": expired, "expiring_users": expiring,
			"online_users": online, "live_streams": live, "stream_requests": streamRequests, "sent_bytes": sentBytes,
			"login_success": loginOK, "login_failure": loginFailure, "failed_tasks": failedTasks, "pending_scans": pendingScans,
			"task_count": taskCount, "task_running": taskRunning, "task_enabled": taskEnabled},
		"trend": trend, "nodes": nodes, "live": liveStreams, "hot": hot, "clients": clients,
		"traffic_basis": "response_body_bytes",
	})
}
