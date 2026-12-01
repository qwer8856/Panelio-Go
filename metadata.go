package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

const metadataLanguage = "zh-CN"
const officialTMDBAPI = "https://api.themoviedb.org/3"

type tmdbClient struct {
	token, baseURL string
	http           *http.Client
	mu             sync.Mutex
	next           time.Time
	blockedUntil   time.Time
}

func newTMDBClient(token string) *tmdbClient {
	token = normalizeTMDBCredential(token)
	return &tmdbClient{token: token, baseURL: officialTMDBAPI, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func normalizeTMDBCredential(token string) string {
	token = strings.TrimSpace(token)
	if strings.HasPrefix(strings.ToLower(token), "bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	return token
}
func (c *tmdbClient) get(ctx context.Context, endpoint string, query url.Values, out any) error {
	if c == nil || c.token == "" {
		return &providerError{Code: "tmdb_not_configured"}
	}
	c.mu.Lock()
	wait := max(time.Until(c.next), 0)
	c.next = time.Now().Add(wait + 350*time.Millisecond)
	c.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	c.mu.Lock()
	blocked := c.blockedUntil
	c.mu.Unlock()
	if time.Now().Before(blocked) {
		return &providerError{Code: "tmdb_rate_limited", RetryAfter: time.Until(blocked)}
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("language", metadataLanguage)
	apiKey := regexp.MustCompile(`^[a-fA-F0-9]{32}$`).MatchString(c.token)
	if apiKey {
		query.Set("api_key", c.token)
	}
	request, err := http.NewRequestWithContext(ctx, "GET", c.baseURL+endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return &providerError{Code: "tmdb_request_failed"}
	}
	if !apiKey {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return &providerError{Code: "tmdb_dns_failed"}
		}
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
			return &providerError{Code: "tmdb_timeout"}
		}
		var certificate x509.UnknownAuthorityError
		var host x509.HostnameError
		var invalid x509.CertificateInvalidError
		if errors.As(err, &certificate) || errors.As(err, &host) || errors.As(err, &invalid) {
			return &providerError{Code: "tmdb_tls_failed"}
		}
		return &providerError{Code: "tmdb_connection_failed"}
	}
	defer response.Body.Close()
	if response.StatusCode == 429 || response.StatusCode == 503 {
		delay := time.Minute
		if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
			delay = time.Duration(min(seconds, 86400)) * time.Second
		} else if instant, err := http.ParseTime(response.Header.Get("Retry-After")); err == nil {
			delay = min(max(time.Until(instant), time.Second), 24*time.Hour)
		}
		c.mu.Lock()
		c.blockedUntil = time.Now().Add(delay)
		c.mu.Unlock()
		return &providerError{Code: "tmdb_rate_limited", RetryAfter: delay}
	}
	if response.StatusCode != 200 {
		code := "tmdb_response_failed"
		if response.StatusCode == 401 || response.StatusCode == 403 {
			code = "tmdb_access_denied"
		}
		if response.StatusCode == 404 {
			code = "tmdb_not_found"
		}
		return &providerError{Code: code}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 2*1024*1024+1))
	if err != nil || len(data) > 2*1024*1024 || json.Unmarshal(data, out) != nil {
		return &providerError{Code: "tmdb_invalid_response"}
	}
	return nil
}

type metadataDocument struct {
	Source        string            `json:"provider,omitempty"`
	ExternalIDs   map[string]string `json:"external_ids,omitempty"`
	ID            int64             `json:"id"`
	Title         string            `json:"title"`
	Name          string            `json:"name"`
	OriginalTitle string            `json:"original_title"`
	OriginalName  string            `json:"original_name"`
	Overview      string            `json:"overview"`
	ReleaseDate   string            `json:"release_date"`
	FirstAirDate  string            `json:"first_air_date"`
	PosterPath    string            `json:"poster_path"`
	BackdropPath  string            `json:"backdrop_path"`
	Runtime       int               `json:"runtime"`
	Genres        []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	} `json:"genres"`
	Credits struct {
		Cast []struct {
			ID          int64  `json:"id"`
			Name        string `json:"name"`
			Character   string `json:"character"`
			ProfilePath string `json:"profile_path"`
		} `json:"cast"`
	} `json:"credits"`
}

func (d metadataDocument) title() string {
	if d.Title != "" {
		return d.Title
	}
	return d.Name
}

var picturePattern = regexp.MustCompile(`^/[a-zA-Z0-9_.-]+$`)

func (d *metadataDocument) clean() {
	if !picturePattern.MatchString(d.PosterPath) {
		d.PosterPath = ""
	}
	if !picturePattern.MatchString(d.BackdropPath) {
		d.BackdropPath = ""
	}
	if len(d.Credits.Cast) > 50 {
		d.Credits.Cast = d.Credits.Cast[:50]
	}
	for i := range d.Credits.Cast {
		if !picturePattern.MatchString(d.Credits.Cast[i].ProfilePath) {
			d.Credits.Cast[i].ProfilePath = ""
		}
	}
}

type mediaGuess struct {
	Title, Year, Type string
	Season, Episode   *int
}

var episodePattern = regexp.MustCompile(`(?i)s(\d{1,3})e(\d{1,4})`)
var yearPattern = regexp.MustCompile(`\b((?:19|20)\d{2})\b`)
var bracketPattern = regexp.MustCompile(`\[[^\]]*\]|\([^)]*\)`)
var releasePattern = regexp.MustCompile(`(?i)\b(?:2160p|1080p|720p|480p|bluray|blu-ray|webrip|web-dl|hdtv|remux|x264|x265|h264|h265)\b.*$`)

func guessMedia(filename string) mediaGuess {
	title := strings.TrimSuffix(path.Base(filename), path.Ext(filename))
	title = strings.ReplaceAll(title, ".", " ")
	title = strings.ReplaceAll(title, "_", " ")
	guess := mediaGuess{Type: "movie"}
	if match := episodePattern.FindStringSubmatchIndex(title); match != nil {
		season, _ := strconv.Atoi(title[match[2]:match[3]])
		episode, _ := strconv.Atoi(title[match[4]:match[5]])
		guess.Type = "tv"
		guess.Season = &season
		guess.Episode = &episode
		title = title[:match[0]]
	}
	if match := yearPattern.FindStringSubmatchIndex(title); match != nil {
		guess.Year = title[match[2]:match[3]]
		title = title[:match[0]]
	}
	title = releasePattern.ReplaceAllString(title, "")
	title = bracketPattern.ReplaceAllString(title, " ")
	guess.Title = strings.Trim(strings.Join(strings.Fields(title), " "), " -")
	return guess
}
func normalizedTitle(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
}

func (api *mediaAPI) tmdbGet(ctx context.Context, endpoint string, query url.Values, out any) error {
	var retryAt time.Time
	err := api.db.QueryRow(ctx, `SELECT retry_at FROM panelio_media.provider_cooldowns WHERE server_id=$1 AND provider='tmdb' AND retry_at>clock_timestamp()`, api.serverID).Scan(&retryAt)
	if err == nil {
		return &providerError{Code: "tmdb_rate_limited", RetryAfter: time.Until(retryAt)}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	err = api.tmdbSnapshot().get(ctx, endpoint, query, out)
	var provider *providerError
	if errors.As(err, &provider) && provider.RetryAfter > 0 {
		_, saveErr := api.db.Exec(ctx, `INSERT INTO panelio_media.provider_cooldowns(server_id,provider,retry_at)
        VALUES($1,'tmdb',clock_timestamp()+$2*interval '1 second') ON CONFLICT(server_id,provider) DO UPDATE SET retry_at=greatest(provider_cooldowns.retry_at,EXCLUDED.retry_at)`, api.serverID, provider.RetryAfter.Seconds())
		if saveErr != nil {
			return saveErr
		}
	}
	return err
}
func (api *mediaAPI) searchMetadata(ctx context.Context, guess mediaGuess, kind string) (int64, error) {
	digest := sha256.Sum256([]byte(kind + "\x00" + normalizedTitle(guess.Title) + "\x00" + guess.Year + "\x00" + metadataLanguage))
	key := hex.EncodeToString(digest[:])
	var data []byte
	var response struct {
		Results []metadataDocument `json:"results"`
	}
	err := api.db.QueryRow(ctx, `SELECT data FROM panelio_media.metadata_search_cache WHERE server_id=$1 AND cache_key=$2 AND fetched_at>clock_timestamp()-interval '1 day'`, api.serverID, key).Scan(&data)
	if err == nil {
		err = json.Unmarshal(data, &response)
	} else if errors.Is(err, pgx.ErrNoRows) {
		query := url.Values{"query": {guess.Title}, "include_adult": {"false"}}
		if guess.Year != "" {
			if kind == "movie" {
				query.Set("year", guess.Year)
			} else {
				query.Set("first_air_date_year", guess.Year)
			}
		}
		err = api.tmdbGet(ctx, "/search/"+kind, query, &response)
		if err == nil {
			if len(response.Results) > 20 {
				return 0, &providerError{Code: "tmdb_invalid_response"}
			}
			data, err = json.Marshal(response)
			if err == nil {
				_, err = api.db.Exec(ctx, `INSERT INTO panelio_media.metadata_search_cache(server_id,cache_key,data) VALUES($1,$2,$3)
            ON CONFLICT(server_id,cache_key) DO UPDATE SET data=EXCLUDED.data,fetched_at=clock_timestamp()`, api.serverID, key, data)
			}
		}
	}
	if err != nil {
		return 0, err
	}
	matches := map[int64]bool{}
	for _, candidate := range response.Results {
		date := candidate.ReleaseDate
		if kind == "tv" {
			date = candidate.FirstAirDate
		}
		yearMatches := guess.Year == "" || (len(date) >= 4 && date[:4] == guess.Year)
		titleMatches := false
		for _, title := range []string{candidate.Title, candidate.Name, candidate.OriginalTitle, candidate.OriginalName} {
			if title != "" && normalizedTitle(title) == normalizedTitle(guess.Title) {
				titleMatches = true
			}
		}
		if candidate.ID > 0 && yearMatches && titleMatches {
			matches[candidate.ID] = true
		}
	}
	if len(matches) == 1 {
		for id := range matches {
			return id, nil
		}
	}
	return 0, nil
}
func (api *mediaAPI) loadMetadata(ctx context.Context, kind string, id int64) (metadataDocument, error) {
	var data []byte
	var doc metadataDocument
	err := api.db.QueryRow(ctx, `SELECT data FROM panelio_media.metadata_cache WHERE server_id=$1 AND provider='tmdb' AND media_type=$2 AND tmdb_id=$3 AND language=$4 AND fetched_at>clock_timestamp()-interval '30 days'`, api.serverID, kind, id, metadataLanguage).Scan(&data)
	if err == nil {
		err = json.Unmarshal(data, &doc)
		return doc, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return doc, err
	}
	err = api.tmdbGet(ctx, "/"+kind+"/"+strconv.FormatInt(id, 10), url.Values{"append_to_response": {"credits"}}, &doc)
	if err != nil {
		return doc, err
	}
	if doc.ID != id || doc.title() == "" {
		return doc, &providerError{Code: "tmdb_invalid_response"}
	}
	doc.clean()
	data, err = json.Marshal(doc)
	if err == nil {
		_, err = api.db.Exec(ctx, `INSERT INTO panelio_media.metadata_cache(server_id,media_type,tmdb_id,language,title,data)
        VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(server_id,provider,media_type,tmdb_id,language) DO UPDATE SET title=EXCLUDED.title,data=EXCLUDED.data,fetched_at=clock_timestamp()`, api.serverID, kind, id, metadataLanguage, doc.title(), data)
	}
	return doc, err
}
func (api *mediaAPI) loadEpisode(ctx context.Context, id int64, season, episode int) ([]byte, error) {
	var data []byte
	err := api.db.QueryRow(ctx, `SELECT data FROM panelio_media.metadata_episode_cache WHERE server_id=$1 AND tmdb_id=$2 AND season=$3 AND episode=$4 AND language=$5 AND fetched_at>clock_timestamp()-interval '30 days'`, api.serverID, id, season, episode, metadataLanguage).Scan(&data)
	if err == nil {
		return data, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	var doc struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		Overview  string `json:"overview"`
		AirDate   string `json:"air_date"`
		StillPath string `json:"still_path"`
		Season    int    `json:"season_number"`
		Episode   int    `json:"episode_number"`
	}
	err = api.tmdbGet(ctx, fmt.Sprintf("/tv/%d/season/%d/episode/%d", id, season, episode), nil, &doc)
	if err != nil {
		return nil, err
	}
	if doc.ID <= 0 || doc.Season != season || doc.Episode != episode {
		return nil, &providerError{Code: "tmdb_invalid_response"}
	}
	if !picturePattern.MatchString(doc.StillPath) {
		doc.StillPath = ""
	}
	return json.Marshal(doc)
}

func (api *mediaAPI) runScrapeJob(ctx context.Context, job *catalogJob) error {
	if job.Payload.STRM != nil && job.Payload.STRM.Store && job.Payload.STRM.SkipScrape {
		return api.finishSTRMGeneration(ctx, job)
	}
	concurrency := job.Payload.Concurrency
	if concurrency == 0 {
		concurrency = 1
	}
	if !validScrapeConcurrency(concurrency) {
		return &providerError{Code: "invalid_scrape_concurrency"}
	}
	// Count a snapshot of remaining eligible files; completed items are not reprocessed on resume.
	var remaining int
	err := api.db.QueryRow(ctx, `SELECT count(*) FROM panelio_media.items i WHERE i.server_id=$1 AND i.available AND i.id>$3
		AND (($4>0 AND i.id=$4) OR ($4=0 AND NOT i.metadata_locked AND i.metadata_state<>'matched'
		AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
		JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
		WHERE e.server_id=i.server_id AND e.item_id=i.id AND l.id=$2 AND s.enabled AND l.enabled)))`,
		api.serverID, job.Payload.LibraryID, job.Cursor, job.Payload.ItemID).Scan(&remaining)
	if err != nil {
		return err
	}
	job.Result.Total = job.Result.Processed + remaining
	data, err := json.Marshal(job.Result)
	if err != nil {
		return err
	}
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET result=$4 WHERE server_id=$1 AND id=$2 AND owner_token=$3
		AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, data)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("catalog ownership lost")
	}
	for {
		rows, err := api.db.Query(ctx, `SELECT i.id,CASE WHEN i.storage_kind='google_drive' THEN i.remote_path ELSE i.relative_path END,i.metadata_revision,coalesce((
   SELECT l.media_type FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
   JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
   WHERE e.server_id=i.server_id AND e.item_id=i.id AND l.id=$2 AND s.enabled AND l.enabled LIMIT 1),'mixed')
   FROM panelio_media.items i WHERE i.server_id=$1 AND i.available AND i.id>$3
   AND (($4>0 AND i.id=$4) OR ($4=0 AND NOT i.metadata_locked AND i.metadata_state<>'matched'
   AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id
   JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id
   WHERE e.server_id=i.server_id AND e.item_id=i.id AND l.id=$2 AND s.enabled AND l.enabled)))
   ORDER BY i.id LIMIT $5`, api.serverID, job.Payload.LibraryID, job.Cursor, job.Payload.ItemID, concurrency)
		if err != nil {
			return err
		}
		var batch []scrapeWork
		for rows.Next() {
			var item scrapeWork
			if err = rows.Scan(&item.id, &item.filename, &item.revision, &item.libraryType); err != nil {
				break
			}
			batch = append(batch, item)
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			if job.Payload.STRM != nil && job.Payload.STRM.Store {
				return api.finishSTRMGeneration(ctx, job)
			}
			tx, err := api.db.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx)
			if err = api.finishCatalogJob(ctx, tx, job, job.Result); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		var pending sync.WaitGroup
		for i := range batch {
			pending.Add(1)
			go func(index int) { defer pending.Done(); api.computeScrape(ctx, job, &batch[index], concurrency) }(i)
		}
		pending.Wait()
		// Commit in ID order. A failed earlier item never advances the persisted cursor past a gap.
		for _, item := range batch {
			if item.err != nil {
				return item.err
			}
			if err = api.saveMetadataMatch(ctx, job, item.id, item.revision, item.kind, item.providerID, item.guess, item.document, item.episode); err != nil {
				return err
			}
		}
	}
}
func (api *mediaAPI) saveMetadataMatch(ctx context.Context, job *catalogJob, id, revision int64, kind string, tmdbID int64, guess mediaGuess, doc metadataDocument, episodeData []byte) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.catalogOwned(ctx, tx, job); err != nil {
		return err
	}
	provider := doc.Source
	if provider == "" {
		provider = "tmdb"
	}
	doc.Source = provider
	state := "review"
	if tmdbID > 0 {
		state = "matched"
	}
	tag, err := tx.Exec(ctx, `UPDATE panelio_media.items SET metadata_state=$4,metadata_revision=metadata_revision+1
        WHERE server_id=$1 AND id=$2 AND metadata_revision=$3 AND available AND ($5 OR NOT metadata_locked)`, api.serverID, id, revision, state, job.Payload.ItemID > 0)
	if err != nil {
		return err
	}
	next := job.Result
	next.Processed++
	if tag.RowsAffected() == 0 {
		next.Skipped++
	} else if tmdbID == 0 {
		next.Review++
	} else {
		next.Matched++
		data, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.metadata_cache(server_id,media_type,tmdb_id,language,title,data,provider)
            VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(server_id,provider,media_type,tmdb_id,language) DO UPDATE SET title=EXCLUDED.title,data=EXCLUDED.data,fetched_at=clock_timestamp()`, api.serverID, kind, tmdbID, metadataLanguage, doc.title(), data, provider)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO panelio_media.item_metadata(server_id,item_id,media_type,tmdb_id,language,season,episode,episode_data,provider)
            VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(server_id,item_id) DO UPDATE SET media_type=EXCLUDED.media_type,tmdb_id=EXCLUDED.tmdb_id,
            provider=EXCLUDED.provider,language=EXCLUDED.language,season=EXCLUDED.season,episode=EXCLUDED.episode,episode_data=EXCLUDED.episode_data,matched_at=clock_timestamp()`, api.serverID, id, kind, tmdbID, metadataLanguage, guess.Season, guess.Episode, episodeData, provider)
		if err != nil {
			return err
		}
		if episodeData != nil && provider == "tmdb" {
			_, err = tx.Exec(ctx, `INSERT INTO panelio_media.metadata_episode_cache(server_id,tmdb_id,season,episode,language,data)
            VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(server_id,tmdb_id,season,episode,language) DO UPDATE SET data=EXCLUDED.data,fetched_at=clock_timestamp()`, api.serverID, tmdbID, guess.Season, guess.Episode, metadataLanguage, episodeData)
			if err != nil {
				return err
			}
		}
	}
	result, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tag, err = tx.Exec(ctx, `UPDATE panelio_media.catalog_jobs SET cursor_item_id=$3,result=$4 WHERE server_id=$1 AND id=$2
		AND owner_token=$5 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, id, result, job.Owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("catalog ownership lost")
	}
	activityState := "completed"
	if next.Skipped > job.Result.Skipped {
		activityState = "skipped"
	} else if tmdbID == 0 {
		activityState = "review"
	}
	if err = api.finishScrapeActivity(ctx, tx, job, id, activityState, provider, doc.title()); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	job.Cursor = id
	job.Result = next
	return nil
}

func (api *mediaAPI) getMetadata(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var state string
	var revision int64
	var locked bool
	var data, episode []byte
	var provider string
	err := api.db.QueryRow(ctx, `SELECT i.metadata_state,i.metadata_revision,i.metadata_locked,c.data,m.episode_data,coalesce(m.provider,'') FROM panelio_media.items i
        LEFT JOIN panelio_media.item_metadata m ON m.server_id=i.server_id AND m.item_id=i.id LEFT JOIN panelio_media.metadata_cache c
        ON c.server_id=m.server_id AND c.provider=m.provider AND c.media_type=m.media_type AND c.tmdb_id=m.tmdb_id AND c.language=m.language
        WHERE i.server_id=$1 AND i.id=$2 AND i.available`, api.serverID, id).Scan(&state, &revision, &locked, &data, &episode, &provider)
	if itemError(w, err) {
		return
	}
	var metadata, episodeValue any
	if len(data) > 0 {
		_ = json.Unmarshal(data, &metadata)
	}
	if len(episode) > 0 {
		_ = json.Unmarshal(episode, &episodeValue)
	}
	writeJSON(w, 200, map[string]any{"state": state, "revision": revision, "locked": locked, "metadata": metadata, "episode": episodeValue, "provider": provider})
}
func (api *mediaAPI) requestMetadataMatch(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		TMDBID    int64  `json:"tmdb_id"`
		MediaType string `json:"media_type"`
		Season    *int   `json:"season"`
		Episode   *int   `json:"episode"`
		Revision  int64  `json:"revision"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.TMDBID <= 0 || (input.MediaType != "movie" && input.MediaType != "tv") || input.Revision < 0 || ((input.Season == nil) != (input.Episode == nil)) ||
		(input.Season != nil && (*input.Season < 0 || *input.Season > 999 || *input.Episode < 1 || *input.Episode > 9999)) || (input.MediaType == "movie" && input.Season != nil) {
		writeError(w, 400, "invalid_metadata_match")
		return
	}
	if api.tmdbSnapshot() == nil || api.tmdbSnapshot().token == "" {
		writeError(w, 409, "tmdb_not_configured")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	revision := input.Revision + 1
	jobID, err := enqueueCatalogJob(ctx, tx, api.serverID, user.ID, "scrape", "item:"+strconv.FormatInt(id, 10), catalogPayload{ItemID: id, TMDBID: input.TMDBID, MediaType: input.MediaType, Season: input.Season, Episode: input.Episode, Revision: revision})
	if err == nil {
		err = tx.QueryRow(ctx, `UPDATE panelio_media.items SET metadata_revision=metadata_revision+1,metadata_locked=true,metadata_state='pending'
        WHERE server_id=$1 AND id=$2 AND available AND metadata_revision=$3 RETURNING metadata_revision`, api.serverID, id, input.Revision).Scan(&revision)
	}
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "metadata_match_requested")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 202, map[string]any{"id": jobID, "revision": revision})
	}
}
