package main

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

func parsePublicURL(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" || parsed.RawPath != "" || strings.ContainsAny(value, "\r\n\\") {
		return "", errors.New("PANELIO_MEDIA_PUBLIC_URL must be an HTTPS public base URL without credentials, query or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}
func strmFileName(value string, id int64) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, value)
	value = strings.Trim(value, " .")
	runes := []rune(value)
	if len(runes) > 100 {
		value = string(runes[:100])
	}
	if value == "" {
		value = "media"
	}
	return fmt.Sprintf("%s [%d].strm", value, id)
}

type strmOptions struct {
	Concurrency *int  `json:"concurrency,omitempty"`
	LibraryID   int64 `json:"library_id"`
	UserID      int64 `json:"user_id"`
	Days        int   `json:"days"`
	IncludeNFO  bool  `json:"include_nfo"`
	Store       bool  `json:"store_in_database,omitempty"`
	SkipScrape  bool  `json:"skip_scrape,omitempty"`
}

// Only export descriptive fields; source URLs and playback credentials never enter NFO.
func strmNFO(kind string, season, episode *int, data, episodeData []byte) ([]byte, error) {
	var doc metadataDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.title() == "" || (kind != "movie" && kind != "tv") || (kind == "tv" && (season == nil || episode == nil)) {
		return nil, nil
	}
	type externalID struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	}
	nfo := struct {
		XMLName       xml.Name
		Title         string       `xml:"title"`
		OriginalTitle string       `xml:"originaltitle,omitempty"`
		ShowTitle     string       `xml:"showtitle,omitempty"`
		Plot          string       `xml:"plot,omitempty"`
		Premiered     string       `xml:"premiered,omitempty"`
		Year          string       `xml:"year,omitempty"`
		Runtime       int          `xml:"runtime,omitempty"`
		Season        *int         `xml:"season,omitempty"`
		Episode       *int         `xml:"episode,omitempty"`
		Genres        []string     `xml:"genre"`
		IDs           []externalID `xml:"uniqueid"`
	}{XMLName: xml.Name{Local: "movie"}, Title: doc.title(), OriginalTitle: doc.OriginalTitle, Plot: doc.Overview, Premiered: doc.ReleaseDate, Runtime: doc.Runtime}
	for _, genre := range doc.Genres {
		nfo.Genres = append(nfo.Genres, genre.Name)
	}
	ids := make(map[string]string)
	for key, value := range doc.ExternalIDs {
		if allowedFilter(key, "tmdb", "tvdb", "imdb", "douban") && value != "" {
			ids[key] = value
		}
	}
	if kind == "movie" && allowedFilter(doc.Source, "tmdb", "tvdb", "douban") && doc.ID > 0 {
		ids[doc.Source] = strconv.FormatInt(doc.ID, 10)
	}
	if kind == "tv" {
		var ep struct {
			Name     string `json:"name"`
			Overview string `json:"overview"`
			AirDate  string `json:"air_date"`
		}
		if len(episodeData) > 0 {
			if err := json.Unmarshal(episodeData, &ep); err != nil {
				return nil, err
			}
		}
		nfo.XMLName.Local = "episodedetails"
		nfo.ShowTitle = doc.title()
		nfo.Title = fmt.Sprintf("%s S%02dE%02d", doc.title(), *season, *episode)
		if ep.Name != "" {
			nfo.Title = ep.Name
		}
		nfo.Plot, nfo.Premiered, nfo.OriginalTitle, nfo.Runtime = ep.Overview, ep.AirDate, "", 0
		nfo.Season, nfo.Episode = season, episode
		// Series IDs must not be advertised as episode IDs.
		ids = map[string]string{}
	}
	if len(nfo.Premiered) >= 4 {
		nfo.Year = nfo.Premiered[:4]
	}
	keys := make([]string, 0, len(ids))
	for key := range ids {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		nfo.IDs = append(nfo.IDs, externalID{key, ids[key]})
	}
	b, err := xml.MarshalIndent(nfo, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}

func (api *mediaAPI) downloadPreparedSTRM(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var exportID int64
	err := api.db.QueryRow(ctx, `SELECT x.id FROM panelio_media.strm_exports x JOIN panelio_media.catalog_jobs j ON j.server_id=x.server_id AND j.id=x.job_id WHERE x.server_id=$1 AND x.job_id=$2 AND j.status='completed'`, api.serverID, id).Scan(&exportID)
	if catalogError(w, err) {
		return
	}
	r.SetPathValue("id", strconv.FormatInt(exportID, 10))
	api.downloadStoredSTRM(w, r, user)
}

func (api *mediaAPI) exportSTRM(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		strmOptions
		Scrape    bool     `json:"scrape_before_export"`
		Providers []string `json:"providers"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	api.writeSTRM(w, r, user, input.strmOptions, input.Scrape, input.Providers)
}

func (api *mediaAPI) writeSTRM(w http.ResponseWriter, r *http.Request, user mediaUser, input strmOptions, scrape bool, providers []string) {
	if input.LibraryID <= 0 || input.UserID <= 0 || input.Days < 1 || input.Days > 30 {
		writeError(w, 400, "invalid_strm_export")
		return
	}
	if scrape {
		input.Store = true
	}
	if input.Store && len(api.integrationSnapshot().transferKey) != 32 {
		writeError(w, 409, "strm_encryption_not_configured")
		return
	}
	input.SkipScrape = !scrape
	if scrape {
		config, _, err := api.scrapingConfig(r.Context())
		if catalogError(w, err) {
			return
		}
		if input.Concurrency == nil {
			input.Concurrency = &config.Concurrency
		}
		if !validScrapeConcurrency(*input.Concurrency) {
			writeError(w, 400, "invalid_scrape_concurrency")
			return
		}
		if providers == nil {
			providers = config.Providers
		}
		if !validMetadataProviders(providers) {
			writeError(w, 400, "invalid_metadata_providers")
			return
		}
		for _, provider := range providers {
			if !api.providerConfigured(provider) {
				writeError(w, 409, provider+"_not_configured")
				return
			}
		}
	}
	if api.playbackPublicAddress(r.Context()) == "" {
		writeError(w, 409, "strm_not_configured")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	var validID int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.users WHERE server_id=$1 AND id=$2 AND NOT is_admin AND NOT disabled
        AND (valid_until IS NULL OR valid_until>clock_timestamp()) FOR SHARE`, api.serverID, input.UserID).Scan(&validID)
	if catalogError(w, err) {
		return
	}
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.libraries WHERE server_id=$1 AND id=$2 AND enabled FOR SHARE`, api.serverID, input.LibraryID).Scan(&validID)
	if catalogError(w, err) {
		return
	}
	rows, err := tx.Query(ctx, `SELECT i.id,coalesce(c.title,i.title),m.media_type,m.season,m.episode,
        CASE WHEN $3 THEN c.data END,
        CASE WHEN $3 THEN m.episode_data END
        FROM panelio_media.items i
        LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id
        LEFT JOIN panelio_media.metadata_cache c ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
        WHERE i.server_id=$1 AND i.available AND EXISTS(SELECT 1 FROM panelio_media.source_entries e
            JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
            WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.enabled AND s.library_id=$2)
        ORDER BY i.id LIMIT 10001`, api.serverID, input.LibraryID, input.IncludeNFO && !scrape)
	if catalogError(w, err) {
		return
	}
	type entry struct {
		ID    int64
		Title string
		NFO   []byte
	}
	var entries []entry
	metadataBytes := 0
	for rows.Next() {
		var item entry
		var kind *string
		var season, episode *int
		var doc, episodeDoc []byte
		if err = rows.Scan(&item.ID, &item.Title, &kind, &season, &episode, &doc, &episodeDoc); err != nil {
			break
		}
		if len(doc) > 0 && kind != nil {
			item.NFO, err = strmNFO(*kind, season, episode, doc, episodeDoc)
			if err != nil {
				break
			}
			metadataBytes += len(item.NFO)
			if metadataBytes > 16*1024*1024 {
				break
			}
		}
		entries = append(entries, item)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if catalogError(w, err) {
		return
	}
	if metadataBytes > 16*1024*1024 {
		writeError(w, 400, "strm_metadata_too_large")
		return
	}
	if len(entries) == 0 {
		writeError(w, 409, "strm_library_empty")
		return
	}
	if len(entries) > 10000 {
		writeError(w, 400, "strm_export_too_large")
		return
	}
	if scrape || input.Store {
		concurrency := 1
		if input.Concurrency != nil {
			concurrency = *input.Concurrency
		}
		id, err := enqueueCatalogJob(ctx, tx, api.serverID, user.ID, "scrape", "library:"+strconv.FormatInt(input.LibraryID, 10), catalogPayload{LibraryID: input.LibraryID, Providers: providers, Concurrency: concurrency, STRM: &input})
		if err == nil {
			err = tx.Commit(ctx)
		}
		if !catalogError(w, err) {
			writeJSON(w, 202, map[string]any{"id": id, "status": "queued", "scrape_before_export": scrape, "store_in_database": input.Store})
		}
		return
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		writeError(w, 500, "strm_creation_failed")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	var exportID int64
	expires := time.Now().UTC().Add(time.Duration(input.Days) * 24 * time.Hour)
	err = tx.QueryRow(ctx, `INSERT INTO panelio_media.strm_exports(server_id,library_id,user_id,token_hash,expires_at) VALUES($1,$2,$3,$4,$5) RETURNING id`, api.serverID, input.LibraryID, input.UserID, hash[:], expires).Scan(&exportID)
	if catalogError(w, err) {
		return
	}
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	nfoCount := 0
	for _, item := range entries {
		file, createErr := archive.Create(strmFileName(item.Title, item.ID))
		if createErr != nil {
			err = createErr
			break
		}
		_, err = fmt.Fprintf(file, "%s/api/v1/strm/%d/%d/stream?key=%s\n", api.playbackPublicAddress(r.Context()), exportID, item.ID, token)
		if err != nil {
			break
		}
		if len(item.NFO) > 0 {
			nfoFile, createErr := archive.Create(strings.TrimSuffix(strmFileName(item.Title, item.ID), ".strm") + ".nfo")
			if createErr != nil {
				err = createErr
				break
			}
			if _, err = nfoFile.Write(item.NFO); err != nil {
				break
			}
			nfoCount++
		}
	}
	if closeErr := archive.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		writeError(w, 500, "strm_creation_failed")
		return
	}
	err = catalogAudit(ctx, tx, api.serverID, user.ID, exportID, "strm_export_created")
	if err == nil {
		err = tx.Commit(ctx)
	}
	if catalogError(w, err) {
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="panelio-strm-%d.zip"`, exportID))
	w.Header().Set("X-Panelio-STRM-Expires", expires.Format(time.RFC3339))
	w.Header().Set("X-Panelio-STRM-NFO-Count", strconv.Itoa(nfoCount))
	w.Header().Set("Content-Length", strconv.Itoa(output.Len()))
	_, _ = w.Write(output.Bytes())
}
func (api *mediaAPI) strmStream(w http.ResponseWriter, r *http.Request) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	exportID, ok := optionalPositiveID(r.PathValue("export"))
	if !ok || exportID <= 0 {
		writeError(w, 404, "media_unavailable")
		return
	}
	token := r.URL.Query().Get("key")
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 || len(token) != 43 {
		writeError(w, 401, "authentication_required")
		return
	}
	hash := sha256.Sum256([]byte(token))
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var user mediaUser
	err = api.db.QueryRow(ctx, `SELECT u.id,u.server_id,u.username,u.is_admin FROM panelio_media.strm_exports x
        JOIN panelio_media.users u ON u.server_id=x.server_id AND u.id=x.user_id
        JOIN panelio_media.libraries l ON l.server_id=x.server_id AND l.id=x.library_id
        WHERE x.server_id=$1 AND x.id=$2 AND x.token_hash=$3 AND NOT x.revoked AND x.expires_at>clock_timestamp()
        AND NOT u.disabled AND NOT u.is_admin AND (u.valid_until IS NULL OR u.valid_until>clock_timestamp()) AND l.enabled
        AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
            WHERE e.server_id=x.server_id AND e.item_id=$4 AND s.library_id=x.library_id AND s.enabled)`, api.serverID, exportID, hash[:], id).
		Scan(&user.ID, &user.ServerID, &user.Username, &user.IsAdmin)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 401, "authentication_required")
		return
	}
	if catalogError(w, err) {
		return
	}
	if trace := requestObservation(r); trace != nil {
		trace.UserID = user.ID
		trace.Username = user.Username
	}
	api.stream(w, r, user)
}
func (api *mediaAPI) listSTRMExports(w http.ResponseWriter, r *http.Request, user mediaUser) {
	limit, offset, ok := pageParameters(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	rows, err := api.db.Query(ctx, `SELECT x.id,x.library_id,l.name AS library_name,u.username,x.user_id,x.expires_at,x.revoked,x.created_at,x.job_id,x.generated_count,x.stored_in_database,
        (x.revoked OR x.expires_at<=clock_timestamp() OR u.disabled OR (u.valid_until IS NOT NULL AND u.valid_until<=clock_timestamp()) OR NOT l.enabled) AS inactive
        FROM panelio_media.strm_exports x JOIN panelio_media.users u ON u.server_id=x.server_id AND u.id=x.user_id
        JOIN panelio_media.libraries l ON l.server_id=x.server_id AND l.id=x.library_id WHERE x.server_id=$1 ORDER BY x.id DESC LIMIT $2 OFFSET $3`, api.serverID, limit, offset)
	if catalogError(w, err) {
		return
	}
	exports, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	jobsRows, err := api.db.Query(ctx, `SELECT j.id,j.kind,j.payload,j.status,j.attempts,j.result,j.result_code,j.created_at,j.available_at,l.name AS library_name,u.username
        FROM panelio_media.catalog_jobs j JOIN panelio_media.libraries l ON l.server_id=j.server_id AND l.id=(j.payload->>'library_id')::bigint
        JOIN panelio_media.users u ON u.server_id=j.server_id AND u.id=(j.payload->'strm_export'->>'user_id')::bigint
        WHERE j.server_id=$1 AND j.kind='scrape' AND j.payload ? 'strm_export' ORDER BY j.id DESC LIMIT $2 OFFSET $3`, api.serverID, limit, offset)
	if catalogError(w, err) {
		return
	}
	jobs, err := pgx.CollectRows(jobsRows, pgx.RowToMap)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"exports": exports, "jobs": jobs})
	}
}
func (api *mediaAPI) revokeSTRM(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `UPDATE panelio_media.strm_exports SET revoked=true WHERE server_id=$1 AND id=$2 AND NOT revoked RETURNING id`, api.serverID, id).Scan(&id)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "strm_export_revoked")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		w.WriteHeader(204)
	}
}
