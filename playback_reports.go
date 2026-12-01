package main

import (
	"encoding/json"
	"net/http"
	"time"
)

// Playback counts come from client session reports, independently of file requests.
func playbackReportWindow(r *http.Request, now time.Time) (time.Time, time.Time, string, bool) {
	zone, _ := time.LoadLocation("Asia/Shanghai")
	now = now.In(zone)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	from, to := day.AddDate(0, 0, -6), now
	switch r.URL.Query().Get("range") {
	case "", "7d":
	case "today":
		from = day
	case "yesterday":
		from, to = day.AddDate(0, 0, -1), day
	case "24h":
		from = now.Truncate(time.Hour).Add(-23 * time.Hour)
	case "30d":
		from = day.AddDate(0, 0, -29)
	case "90d":
		from = day.AddDate(0, 0, -89)
	case "custom":
		var err error
		from, err = time.ParseInLocation("2006-01-02", r.URL.Query().Get("from"), zone)
		if err != nil {
			return from, to, "", false
		}
		to, err = time.ParseInLocation("2006-01-02", r.URL.Query().Get("to"), zone)
		if err != nil {
			return from, to, "", false
		}
		to = to.AddDate(0, 0, 1)
		if to.After(now) {
			to = now
		}
	default:
		return from, to, "", false
	}
	grain := r.URL.Query().Get("grain")
	if grain == "" {
		grain = "day"
		if to.Sub(from) <= 24*time.Hour {
			grain = "hour"
		}
	}
	if !from.Before(to) || to.Sub(from) > 366*24*time.Hour {
		return from, to, grain, false
	}
	switch grain {
	case "hour":
		if to.Sub(from) > 31*24*time.Hour {
			return from, to, grain, false
		}
	case "day", "week", "month":
	default:
		return from, to, grain, false
	}
	return from, to, grain, true
}

func (api *mediaAPI) playbackReports(w http.ResponseWriter, r *http.Request, user mediaUser) {
	now := time.Now()
	from, to, grain, ok := playbackReportWindow(r, now)
	if !ok {
		writeError(w, 400, "invalid_time_range")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var raw []byte
	err := api.db.QueryRow(ctx, `WITH sessions AS MATERIALIZED (
 SELECT p.*,greatest(p.started_at,least($3,CASE WHEN p.state IN('playing','paused') AND p.last_seen_at>$5::timestamptz-interval '45 seconds' THEN $5 ELSE coalesce(p.stopped_at,p.last_seen_at) END)) end_at
 FROM panelio_media.playback_sessions p WHERE p.server_id=$1 AND p.started_at<$3 AND p.started_at IS NOT NULL
 AND coalesce(p.stopped_at,p.last_seen_at)>=$2
 ), plays AS MATERIALIZED (
 SELECT p.*,u.username,i.title,coalesce(m.media_type,'') media_type FROM sessions p
 JOIN panelio_media.users u ON u.server_id=p.server_id AND u.id=p.user_id
 JOIN panelio_media.items i ON i.server_id=p.server_id AND i.id=p.item_id
 LEFT JOIN panelio_media.item_metadata m ON m.server_id=p.server_id AND m.item_id=p.item_id
 WHERE p.started_at>=$2 AND p.started_at<$3
 ), traffic AS MATERIALIZED (
 SELECT * FROM panelio_media.http_events WHERE server_id=$1 AND event_type='stream' AND sent_bytes>0 AND created_at>=$2 AND created_at<$3
 ), edges AS (
 SELECT greatest(started_at,$2) at,1 delta FROM sessions WHERE end_at>greatest(started_at,$2)
 UNION ALL SELECT end_at,-1 FROM sessions WHERE end_at>greatest(started_at,$2)
 ), concurrency AS (
 SELECT at,sum(sum(delta)) OVER(ORDER BY at) value FROM edges GROUP BY at
 ), buckets AS (
 SELECT date_trunc($4,started_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' at,count(*) plays,count(DISTINCT user_id) users,0::bigint bytes FROM plays GROUP BY 1
 UNION ALL SELECT date_trunc($4,created_at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai',0,0,sum(sent_bytes) FROM traffic GROUP BY 1
 ), ranked_users AS (
 SELECT user_id,min(username) name,count(*) plays FROM plays GROUP BY user_id
 ), user_bytes AS (SELECT user_id,sum(sent_bytes) bytes FROM traffic GROUP BY user_id),
 ranked_items AS (SELECT item_id,min(title) name,min(media_type) media_type,count(*) plays,count(DISTINCT user_id) users FROM plays GROUP BY item_id),
 ranked_clients AS (SELECT coalesce(nullif(client,''),'未知客户端') name,count(*) plays,count(DISTINCT user_id) users,count(DISTINCT device_id) devices FROM plays GROUP BY 1)
 SELECT jsonb_build_object(
 'summary',jsonb_build_object('active_users',(SELECT count(DISTINCT user_id) FROM plays),'plays',(SELECT count(*) FROM plays),'watched_ms',NULL,'bytes',(SELECT coalesce(sum(sent_bytes),0) FROM traffic),'peak_concurrent',(SELECT coalesce(max(value),0) FROM concurrency),'media',(SELECT count(DISTINCT item_id) FROM plays),'devices',(SELECT count(DISTINCT nullif(device_id,'')) FROM plays)),
 'buckets',coalesce((SELECT jsonb_agg(t ORDER BY at) FROM (SELECT at,sum(plays) plays,sum(users) users,sum(bytes) bytes FROM buckets GROUP BY at) t),'[]'::jsonb),
 'concurrency',coalesce((SELECT jsonb_agg(t ORDER BY at) FROM (SELECT date_trunc($4,at AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai' at,max(value) peak,(array_agg(value ORDER BY at DESC))[1] ending FROM concurrency GROUP BY 1) t),'[]'::jsonb),
 'heatmap',coalesce((SELECT jsonb_agg(t ORDER BY "day","hour") FROM (SELECT to_char(started_at AT TIME ZONE 'Asia/Shanghai','YYYY-MM-DD') AS "day",extract(hour FROM started_at AT TIME ZONE 'Asia/Shanghai') AS "hour",count(*) plays FROM plays GROUP BY 1,2) t),'[]'::jsonb),
 'users',coalesce((SELECT jsonb_agg(t) FROM (SELECT u.user_id,u.name,u.plays,coalesce(b.bytes,0) bytes FROM ranked_users u LEFT JOIN user_bytes b USING(user_id) ORDER BY u.plays DESC,u.user_id LIMIT 20) t),'[]'::jsonb),
 'hot',coalesce((SELECT jsonb_agg(t) FROM (SELECT * FROM ranked_items ORDER BY plays DESC,item_id LIMIT 20) t),'[]'::jsonb),
 'clients',coalesce((SELECT jsonb_agg(t) FROM (SELECT * FROM ranked_clients ORDER BY plays DESC,name LIMIT 30) t),'[]'::jsonb),
 'inactive',coalesce((SELECT jsonb_agg(t) FROM (SELECT u.id,u.username,coalesce(p.plays,0) plays,u.valid_until,(SELECT max(started_at) FROM panelio_media.playback_sessions s WHERE s.server_id=u.server_id AND s.user_id=u.id) last_played_at FROM panelio_media.users u LEFT JOIN ranked_users p ON p.user_id=u.id WHERE u.server_id=$1 AND NOT u.disabled AND u.valid_until IS NOT NULL ORDER BY coalesce(p.plays,0),u.id LIMIT 100) t),'[]'::jsonb)
 )`, api.serverID, from, to, grain, now).Scan(&raw)
	if catalogError(w, err) {
		return
	}
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		writeError(w, 500, "report_read_failed")
		return
	}
	data["from"], data["to"], data["grain"], data["updated_at"] = from, to, grain, now
	data["watch_duration_available"] = false
	writeJSON(w, 200, data)
}
