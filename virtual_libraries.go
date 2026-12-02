package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type virtualLibraryConfig struct {
	Type          string `json:"type"`
	Smart         string `json:"smart"`
	URL           string `json:"url"`
	ItemsPath     string `json:"items_path"`
	IDField       string `json:"id_field"`
	TitleField    string `json:"title_field"`
	MediaType     string `json:"media_type"`
	WindowDays    int    `json:"window_days"`
	Limit         int    `json:"limit"`
	IntervalHours int    `json:"interval_hours"`
	HasHeaders    bool   `json:"has_headers"`
}

func validPublicURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(address) > 2048 {
		return false
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		return publicAddress(ip)
	}
	host := strings.ToLower(u.Hostname())
	return host != "localhost" && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}
func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("198.18.0.0/15").Contains(ip) && !netip.MustParsePrefix("0.0.0.0/8").Contains(ip)
}
func publicHTTPClient() *http.Client {
	tr := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, errors.New("no public address")
		}
		for _, ip := range ips {
			if !publicAddress(ip) {
				return nil, errors.New("private upstream rejected")
			}
		}
		d := net.Dialer{Timeout: 10 * time.Second}
		var last error
		for _, ip := range ips {
			c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if e == nil {
				return c, nil
			}
			last = e
		}
		return nil, last
	}
	return &http.Client{Transport: tr, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func validVirtualConfig(c virtualLibraryConfig) bool {
	if c.Limit < 1 || c.Limit > 1000 || c.WindowDays < 1 || c.WindowDays > 366 || c.IntervalHours < 1 || c.IntervalHours > 168 || !allowedFilter(c.MediaType, "mixed", "movie", "tv") {
		return false
	}
	if c.Type == "smart" {
		return allowedFilter(c.Smart, "watching", "cache")
	}
	return c.Type == "api" && validPublicURL(c.URL) && len(c.ItemsPath) < 200 && len(c.IDField) < 100 && len(c.TitleField) < 100
}
func (api *mediaAPI) writeVirtualLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Name        string               `json:"name"`
		Description string               `json:"description"`
		Enabled     bool                 `json:"enabled"`
		Revision    int64                `json:"revision"`
		Config      virtualLibraryConfig `json:"config"`
		Headers     *map[string]string   `json:"headers"`
		CoverURL    *string              `json:"cover_url"`
		CoverData   *string              `json:"cover_data_url"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid_virtual_library")
		return
	}
	if !validLabel(input.Name) || len(input.Description) > 2000 || !validVirtualConfig(input.Config) {
		writeError(w, 400, "invalid_virtual_library")
		return
	}
	cover, valid := parseLibraryCover(libraryEditorInput{CoverURL: input.CoverURL, CoverData: input.CoverData})
	if !valid {
		writeError(w, 400, "invalid_library_cover")
		return
	}
	id := int64(0)
	if r.Method == "PATCH" {
		var ok bool
		id, ok = requestID(w, r)
		if !ok {
			return
		}
	}
	key := api.integrationSnapshot().transferKey
	var secret []byte
	if input.Headers != nil && len(*input.Headers) > 0 {
		if len(key) != 32 {
			writeError(w, 409, "strm_encryption_not_configured")
			return
		}
		if len(*input.Headers) > 8 {
			writeError(w, 400, "invalid_virtual_headers")
			return
		}
		for k, v := range *input.Headers {
			if !allowedFilter(strings.ToLower(k), "authorization", "x-api-key", "api-key", "accept") || len(v) > 4096 || strings.ContainsAny(v, "\x00\r\n") {
				writeError(w, 400, "invalid_virtual_headers")
				return
			}
		}
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	input.Config.HasHeaders = false
	if id > 0 {
		_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM panelio_media.library_virtual_secrets WHERE server_id=$1 AND library_id=$2)`, api.serverID, id).Scan(&input.Config.HasHeaders)
	}
	if input.Headers != nil {
		input.Config.HasHeaders = len(*input.Headers) > 0
	}
	config, _ := json.Marshal(input.Config)
	if id == 0 {
		err = tx.QueryRow(ctx, `INSERT INTO panelio_media.libraries(server_id,library_key,name,media_type,enabled,kind,description,virtual_config,cover_url,cover_content,cover_type) VALUES($1,$2,$3,$4,$5,'virtual',$6,$7,$8,$9,$10) RETURNING id`, api.serverID, randomID(), input.Name, input.Config.MediaType, input.Enabled, input.Description, config, cover.url, cover.content, cover.mime).Scan(&id)
	} else {
		err = tx.QueryRow(ctx, `UPDATE panelio_media.libraries SET name=$3,description=$4,enabled=$5,media_type=$6,virtual_config=$7,revision=revision+1,virtual_next_at=clock_timestamp(),virtual_owner=NULL,virtual_lease_until=NULL,cover_url=CASE WHEN $9 THEN $10 ELSE cover_url END,cover_content=CASE WHEN $9 THEN $11 ELSE cover_content END,cover_type=CASE WHEN $9 THEN $12 ELSE cover_type END WHERE server_id=$1 AND id=$2 AND kind='virtual' AND revision=$8 RETURNING id`, api.serverID, id, input.Name, input.Description, input.Enabled, input.Config.MediaType, config, input.Revision, cover.changed, cover.url, cover.content, cover.mime).Scan(&id)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.sources(server_id,library_id,source_key,name,kind,root_path,display_path) VALUES($1,$2,$3,'动态片单','virtual','.','动态片单') ON CONFLICT(server_id,source_key) DO NOTHING`, api.serverID, id, "virtual-"+strconv.FormatInt(id, 10))
	}
	if err == nil && input.Headers != nil {
		if len(*input.Headers) == 0 {
			_, err = tx.Exec(ctx, `DELETE FROM panelio_media.library_virtual_secrets WHERE server_id=$1 AND library_id=$2`, api.serverID, id)
		} else {
			plain, _ := json.Marshal(*input.Headers)
			secret, err = encryptIntegrationConfig(key, plain, fmt.Sprintf("%d:virtual:%d", api.serverID, id))
			if err == nil {
				_, err = tx.Exec(ctx, `INSERT INTO panelio_media.library_virtual_secrets VALUES($1,$2,$3) ON CONFLICT(server_id,library_id) DO UPDATE SET encrypted_headers=EXCLUDED.encrypted_headers`, api.serverID, id, secret)
			}
		}
	}
	if err == nil {
		err = refreshAvailability(ctx, tx, api.serverID)
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "library_configured")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"id": id, "status": "queued"})
	}
}

func (api *mediaAPI) refreshVirtualLibrary(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.libraries SET virtual_next_at=clock_timestamp(),virtual_status='queued' WHERE server_id=$1 AND id=$2 AND kind='virtual' AND enabled`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 409, "catalog_state_conflict")
		return
	}
	writeJSON(w, 202, map[string]any{"id": id, "status": "queued"})
}

type virtualRank struct {
	ID          int64
	Kind, Title string
}

func jsonField(value any, path string) any {
	for _, part := range strings.Split(strings.TrimPrefix(path, "$."), ".") {
		if part == "" {
			continue
		}
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[part]
	}
	return value
}
func virtualRanks(value any, c virtualLibraryConfig) ([]virtualRank, error) {
	if c.ItemsPath != "" {
		value = jsonField(value, c.ItemsPath)
	} else {
		if _, ok := value.([]any); !ok {
			for _, p := range []string{"results", "items", "data.list", "data", "list", "subjects"} {
				if arr, ok := jsonField(value, p).([]any); ok {
					value = arr
					break
				}
			}
		}
	}
	arr, ok := value.([]any)
	if !ok {
		return nil, errors.New("virtual_invalid_response")
	}
	out := []virtualRank{}
	for _, entry := range arr {
		if len(out) >= c.Limit {
			break
		}
		idField := c.IDField
		if idField == "" {
			idField = "tmdb_id"
		}
		id := mapNumber(jsonField(entry, idField))
		if id == 0 && c.IDField == "" {
			id = mapNumber(jsonField(entry, "id"))
		}
		if s, ok := jsonField(entry, idField).(string); ok {
			id, _ = strconv.ParseInt(s, 10, 64)
		}
		titleField := c.TitleField
		if titleField == "" {
			titleField = "title"
		}
		title, _ := jsonField(entry, titleField).(string)
		if title == "" {
			title, _ = jsonField(entry, "name").(string)
		}
		if len(title) > 512 {
			title = string([]rune(title)[:128])
		}
		kind := c.MediaType
		if kind == "mixed" {
			kind, _ = jsonField(entry, "media_type").(string)
			if kind == "" {
				kind = "movie"
			}
		}
		if kind != "movie" && kind != "tv" {
			continue
		}
		if id <= 0 && title == "" {
			continue
		}
		out = append(out, virtualRank{max(id, 0), kind, title})
	}
	return out, nil
}
func (api *mediaAPI) runVirtualLibraries(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	owner := randomID()
	var id, revision int64
	var raw []byte
	err := api.db.QueryRow(ctx, `UPDATE panelio_media.libraries SET virtual_owner=$2,virtual_lease_until=clock_timestamp()+interval '2 minutes' WHERE id=(SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND kind='virtual' AND enabled AND virtual_next_at<=clock_timestamp() AND (virtual_lease_until IS NULL OR virtual_lease_until<clock_timestamp()) ORDER BY virtual_next_at,id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING id,revision,virtual_config`, api.serverID, owner).Scan(&id, &revision, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var c virtualLibraryConfig
	if json.Unmarshal(raw, &c) != nil || !validVirtualConfig(c) {
		return api.virtualFailed(ctx, id, owner, "virtual_invalid_config")
	}
	ranks := []virtualRank{}
	cached := []int64{}
	if c.Type == "api" {
		req, e := http.NewRequestWithContext(ctx, "GET", c.URL, nil)
		if e != nil {
			return api.virtualFailed(ctx, id, owner, "virtual_invalid_config")
		}
		req.Header.Set("Accept", "application/json")
		var encrypted []byte
		e = api.db.QueryRow(ctx, `SELECT encrypted_headers FROM panelio_media.library_virtual_secrets WHERE server_id=$1 AND library_id=$2`, api.serverID, id).Scan(&encrypted)
		if e == nil {
			plain, e := decryptIntegrationConfig(api.integrationSnapshot().transferKey, encrypted, fmt.Sprintf("%d:virtual:%d", api.serverID, id))
			if e != nil {
				return api.virtualFailed(ctx, id, owner, "virtual_credentials_unavailable")
			}
			var headers map[string]string
			if json.Unmarshal(plain, &headers) != nil {
				return api.virtualFailed(ctx, id, owner, "virtual_credentials_unavailable")
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
		} else if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		client := api.virtualHTTP
		if client == nil {
			client = publicHTTPClient()
		}
		defer client.CloseIdleConnections()
		res, e := client.Do(req)
		if e != nil {
			return api.virtualFailed(ctx, id, owner, "virtual_connection_failed")
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return api.virtualFailed(ctx, id, owner, "virtual_http_"+strconv.Itoa(res.StatusCode))
		}
		bytes, e := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
		if e != nil || len(bytes) > 8<<20 {
			return api.virtualFailed(ctx, id, owner, "virtual_response_too_large")
		}
		var data any
		if json.Unmarshal(bytes, &data) != nil {
			return api.virtualFailed(ctx, id, owner, "virtual_invalid_response")
		}
		ranks, e = virtualRanks(data, c)
		if e != nil {
			return api.virtualFailed(ctx, id, owner, "virtual_invalid_response")
		}
	} else if c.Smart == "cache" {
		rows, e := api.db.Query(ctx, `SELECT ci.item_id,ci.cache_key FROM panelio_media.cached_media_items ci JOIN panelio_media.items i ON i.server_id=ci.server_id AND i.id=ci.item_id WHERE ci.server_id=$1 AND ci.expires_at>clock_timestamp() AND i.available ORDER BY ci.expires_at DESC LIMIT $2`, api.serverID, c.Limit)
		if e != nil {
			return e
		}
		type candidate struct {
			ID  int64
			Key string
		}
		entries, e := pgx.CollectRows(rows, pgx.RowToStructByPos[candidate])
		if e != nil {
			return e
		}
		root, e := api.cacheDir("vfs")
		if e == nil {
			defer root.Close()
			for _, entry := range entries {
				if info, e := root.Stat(entry.Key); e == nil && info.Mode().IsRegular() {
					cached = append(cached, entry.ID)
				}
			}
		}
	}
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var check int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND revision=$3 AND enabled AND virtual_owner=$4 FOR UPDATE`, api.serverID, id, revision, owner).Scan(&check)
	if err != nil {
		return err
	}
	var source int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.sources WHERE server_id=$1 AND library_id=$2 AND kind='virtual' FOR UPDATE`, api.serverID, id).Scan(&source)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.source_entries WHERE server_id=$1 AND source_id=$2`, api.serverID, source)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM panelio_media.virtual_rank_entries WHERE server_id=$1 AND library_id=$2`, api.serverID, id)
	if err != nil {
		return err
	}
	physical := `SELECT DISTINCT ON(e.item_id) e.item_id,e.source_path FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id JOIN panelio_media.items i ON i.server_id=e.server_id AND i.id=e.item_id LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id LEFT JOIN panelio_media.metadata_cache mc ON mc.server_id=m.server_id AND mc.provider=m.provider AND mc.media_type=m.media_type AND mc.tmdb_id=m.tmdb_id AND mc.language=m.language WHERE e.server_id=$1 AND s.kind<>'virtual' AND s.enabled AND l.enabled AND i.available `
	if c.Type == "api" {
		for position, rank := range ranks {
			if _, err = tx.Exec(ctx, `INSERT INTO panelio_media.virtual_rank_entries VALUES($1,$2,$3,'tmdb',$4,$5,$6)`, api.serverID, id, position, rank.Kind, rank.ID, rank.Title); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.source_entries(server_id,source_id,item_id,source_path) SELECT $1,$2,p.item_id,p.source_path FROM (`+physical+` AND (m.media_type=$3) AND ((m.provider='tmdb' AND m.tmdb_id=$4 AND $4>0) OR ($4=0 AND lower(mc.title)=lower($5))) ORDER BY e.item_id,s.id) p ON CONFLICT DO NOTHING`, api.serverID, source, rank.Kind, rank.ID, rank.Title)
			if err != nil {
				return err
			}
		}
	} else if c.Smart == "cache" {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.source_entries(server_id,source_id,item_id,source_path) SELECT $1,$2,p.item_id,p.source_path FROM (`+physical+` AND e.item_id=ANY($3::bigint[]) AND ($4='mixed' OR m.media_type=$4) ORDER BY e.item_id,s.id) p`, api.serverID, source, cached, c.MediaType)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.source_entries(server_id,source_id,item_id,source_path) SELECT $1,$2,p.item_id,p.source_path FROM (`+physical+` AND EXISTS(SELECT 1 FROM panelio_media.playback_sessions ps WHERE ps.server_id=i.server_id AND ps.item_id=i.id AND ps.started_at>=clock_timestamp()-$3*interval '1 day') AND ($5='mixed' OR m.media_type=$5) ORDER BY e.item_id,s.id) p ORDER BY (SELECT count(DISTINCT ps.user_id) FROM panelio_media.playback_sessions ps WHERE ps.server_id=$1 AND ps.item_id=p.item_id AND ps.started_at>=clock_timestamp()-$3*interval '1 day') DESC,p.item_id LIMIT $4`, api.serverID, source, c.WindowDays, c.Limit, c.MediaType)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.libraries SET virtual_status='completed',virtual_updated_at=clock_timestamp(),virtual_next_at=clock_timestamp()+$4*interval '1 hour',virtual_owner=NULL,virtual_lease_until=NULL WHERE server_id=$1 AND id=$2 AND virtual_owner=$3`, api.serverID, id, owner, c.IntervalHours)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (api *mediaAPI) virtualFailed(ctx context.Context, id int64, owner, code string) error {
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.libraries SET virtual_status=$4,virtual_next_at=clock_timestamp()+interval '5 minutes',virtual_owner=NULL,virtual_lease_until=NULL WHERE server_id=$1 AND id=$2 AND virtual_owner=$3`, api.serverID, id, owner, code)
	return err
}
