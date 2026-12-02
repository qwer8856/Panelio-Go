package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

func metadataEndpoint(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
func metadataAPIURL(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	u, e := url.Parse(value)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || strings.ContainsAny(value, "\r\n\\") || len(value) > 2048 {
		return "", errors.New("metadata API must use HTTPS without credentials, query or fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}
func normalizeTMDBAPIURL(value string) string {
	u, err := url.Parse(value)
	if err == nil && (strings.EqualFold(u.Hostname(), "api.themoviedb.org") || strings.EqualFold(u.Hostname(), "api.tmdb.org")) && (u.Path == "" || u.Path == "/" || u.Path == "/3" || u.Path == "/3/") {
		return officialTMDBAPI
	}
	return strings.TrimRight(value, "/")
}

type scrapingSettings struct {
	Providers   []string `json:"providers"`
	Concurrency int      `json:"concurrency,omitempty"`
}

func validMetadataProviders(values []string) bool {
	if len(values) < 1 || len(values) > 4 {
		return false
	}
	seen := map[string]bool{}
	for _, p := range values {
		if !allowedFilter(p, "tmdb", "tvdb", "douban", "nfo") || seen[p] {
			return false
		}
		seen[p] = true
	}
	return true
}
func (api *mediaAPI) scrapingConfig(ctx context.Context) (scrapingSettings, int64, error) {
	c := scrapingSettings{Providers: []string{"tmdb"}, Concurrency: 1}
	rev, e := api.readModule(ctx, "scraping", &c)
	if c.Concurrency == 0 {
		c.Concurrency = 1
	}
	return c, rev, e
}
func validScrapeConcurrency(n int) bool { return n >= 1 && n <= 20 }
func (api *mediaAPI) providerConfigured(provider string) bool {
	rt := api.integrationSnapshot()
	switch provider {
	case "tmdb":
		return api.tmdbSnapshot() != nil && api.tmdbSnapshot().token != ""
	case "tvdb":
		return rt.config.tvdbKey != ""
	case "douban":
		return rt.config.doubanURL != ""
	case "nfo":
		return api.root != nil
	}
	return false
}
func (api *mediaAPI) metadataProviderStatus() []map[string]any {
	out := []map[string]any{}
	for _, p := range []string{"tmdb", "tvdb", "douban", "nfo"} {
		out = append(out, map[string]any{"id": p, "configured": api.providerConfigured(p)})
	}
	return out
}
func (api *mediaAPI) checkExternalMetadata(w http.ResponseWriter, r *http.Request, user mediaUser) {
	p := strings.Split(r.URL.Path, "/")[len(strings.Split(r.URL.Path, "/"))-2]
	if !api.providerConfigured(p) {
		writeJSON(w, 200, map[string]any{"configured": false, "connected": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	rt := api.integrationSnapshot()
	c := rt.tvdb
	endpoint := "/search"
	q := url.Values{"query": {"Panelio"}, "limit": {"1"}}
	if p == "douban" {
		c = rt.douban
		endpoint = "/movie/search"
		q = url.Values{"q": {"Panelio"}, "count": {"1"}}
	}
	var body map[string]json.RawMessage
	err := api.externalGet(ctx, p, c, endpoint, q, &body)
	if err == nil {
		field := "data"
		if p == "douban" {
			field = "subjects"
		}
		var rows []any
		if json.Unmarshal(body[field], &rows) != nil {
			err = errors.New("invalid provider response")
		}
	}
	writeJSON(w, 200, map[string]any{"configured": true, "connected": err == nil})
}

type externalMetadataClient struct {
	provider, base, key, pin string
	http                     *http.Client
	mu                       sync.Mutex
	token                    string
	expires                  time.Time
	next                     time.Time
	blockedUntil             time.Time
}

func newExternalMetadataClient(provider, base, key, pin string) *externalMetadataClient {
	if provider == "tvdb" {
		base = metadataEndpoint(base, "https://api4.thetvdb.com/v4")
	}
	return &externalMetadataClient{provider: provider, base: base, key: key, pin: pin, http: &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (c *externalMetadataClient) request(ctx context.Context, method, endpoint string, q url.Values, body any, token string, out any) error {
	var input io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		input = bytes.NewReader(b)
	}
	target := c.base + endpoint
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, e := http.NewRequestWithContext(ctx, method, target, input)
	if e != nil {
		return &providerError{Code: c.provider + "_request_failed"}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return &providerError{Code: c.provider + "_connection_failed"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode == 503 {
		delay := time.Minute
		if n, e := strconv.Atoi(resp.Header.Get("Retry-After")); e == nil && n > 0 {
			delay = time.Duration(min(n, 86400)) * time.Second
		}
		return &providerError{Code: c.provider + "_rate_limited", RetryAfter: delay}
	}
	if resp.StatusCode == 404 {
		return &providerError{Code: c.provider + "_not_found"}
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return &providerError{Code: c.provider + "_access_denied"}
	}
	if resp.StatusCode != 200 {
		return &providerError{Code: c.provider + "_response_failed"}
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if e != nil || len(b) > 2<<20 || json.Unmarshal(b, out) != nil {
		return &providerError{Code: c.provider + "_invalid_response"}
	}
	return nil
}
func (c *externalMetadataClient) get(ctx context.Context, endpoint string, q url.Values, out any) error {
	c.mu.Lock()
	wait := max(time.Until(c.next), 0)
	c.next = time.Now().Add(wait + 400*time.Millisecond)
	c.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	c.mu.Lock()
	if time.Now().Before(c.blockedUntil) {
		delay := time.Until(c.blockedUntil)
		c.mu.Unlock()
		return &providerError{Code: c.provider + "_rate_limited", RetryAfter: delay}
	}
	token := c.key
	if c.provider == "tvdb" {
		if c.token == "" || time.Now().After(c.expires) {
			var login struct {
				Status string `json:"status"`
				Data   struct {
					Token string `json:"token"`
				} `json:"data"`
			}
			body := map[string]string{"apikey": c.key}
			if c.pin != "" {
				body["pin"] = c.pin
			}
			if e := c.request(ctx, "POST", "/login", nil, body, "", &login); e != nil {
				c.mu.Unlock()
				return e
			}
			if login.Status != "success" || login.Data.Token == "" {
				c.mu.Unlock()
				return &providerError{Code: "tvdb_access_denied"}
			}
			c.token = login.Data.Token
			c.expires = time.Now().Add(24 * time.Hour)
		}
		token = c.token
	}
	c.mu.Unlock()
	err := c.request(ctx, "GET", endpoint, q, nil, token, out)
	var pe *providerError
	if errors.As(err, &pe) && pe.RetryAfter > 0 {
		c.mu.Lock()
		c.blockedUntil = time.Now().Add(pe.RetryAfter)
		c.mu.Unlock()
	}
	if errors.As(err, &pe) && pe.Code == "tvdb_access_denied" {
		c.mu.Lock()
		if c.token == token {
			c.token = ""
		}
		c.mu.Unlock()
	}
	return err
}
func (api *mediaAPI) externalGet(ctx context.Context, provider string, c *externalMetadataClient, endpoint string, q url.Values, out any) error {
	var retry time.Time
	e := api.db.QueryRow(ctx, `SELECT retry_at FROM panelio_media.provider_cooldowns WHERE server_id=$1 AND provider=$2 AND retry_at>clock_timestamp()`, api.serverID, provider).Scan(&retry)
	if e == nil {
		return &providerError{Code: provider + "_rate_limited", RetryAfter: time.Until(retry)}
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if c == nil {
		return &providerError{Code: provider + "_not_configured"}
	}
	e = c.get(ctx, endpoint, q, out)
	var pe *providerError
	if errors.As(e, &pe) && pe.RetryAfter > 0 {
		_, save := api.db.Exec(ctx, `INSERT INTO panelio_media.provider_cooldowns(server_id,provider,retry_at) VALUES($1,$2,clock_timestamp()+$3*interval '1 second') ON CONFLICT(server_id,provider) DO UPDATE SET retry_at=greatest(provider_cooldowns.retry_at,EXCLUDED.retry_at)`, api.serverID, provider, pe.RetryAfter.Seconds())
		if save != nil {
			return save
		}
	}
	return e
}

type providerMatch struct {
	Provider, Kind string
	ID             int64
	Document       metadataDocument
	Episode        json.RawMessage
}

func (api *mediaAPI) matchExternal(ctx context.Context, provider string, g mediaGuess, kind string) (*providerMatch, error) {
	// Cache includes provider, title, year and episode: identifiers from different providers never collide.
	digest := sha256.Sum256([]byte(provider + "\x00" + kind + "\x00" + normalizedTitle(g.Title) + "\x00" + g.Year + "\x00" + episodeKey(g)))
	key := provider + ":" + hex.EncodeToString(digest[:])
	var cached []byte
	var result *providerMatch
	e := api.db.QueryRow(ctx, `SELECT data FROM panelio_media.metadata_search_cache WHERE server_id=$1 AND cache_key=$2 AND fetched_at>clock_timestamp()-interval '1 day'`, api.serverID, key).Scan(&cached)
	if e == nil {
		e = json.Unmarshal(cached, &result)
		return result, e
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return nil, e
	}
	if provider == "tvdb" {
		result, e = api.matchTVDB(ctx, g, kind)
	} else {
		result, e = api.matchDouban(ctx, g, kind)
	}
	if e != nil {
		return nil, e
	}
	b, e := json.Marshal(result)
	if e == nil {
		_, e = api.db.Exec(ctx, `INSERT INTO panelio_media.metadata_search_cache(server_id,cache_key,data) VALUES($1,$2,$3) ON CONFLICT(server_id,cache_key) DO UPDATE SET data=EXCLUDED.data,fetched_at=clock_timestamp()`, api.serverID, key, b)
	}
	return result, e
}
func episodeKey(g mediaGuess) string {
	if g.Season == nil || g.Episode == nil {
		return ""
	}
	return strconv.Itoa(*g.Season) + ":" + strconv.Itoa(*g.Episode)
}
func (api *mediaAPI) matchTVDB(ctx context.Context, g mediaGuess, kind string) (*providerMatch, error) {
	c := api.integrationSnapshot().tvdb
	t := "movie"
	if kind == "tv" {
		t = "series"
	}
	var search struct {
		Status string `json:"status"`
		Data   []struct {
			ID           string            `json:"tvdb_id"`
			Name         string            `json:"name"`
			Year         string            `json:"year"`
			Type         string            `json:"type"`
			Translations map[string]string `json:"translations"`
		} `json:"data"`
	}
	q := url.Values{"query": {g.Title}, "type": {t}, "limit": {"50"}}
	if g.Year != "" {
		q.Set("year", g.Year)
	}
	if e := api.externalGet(ctx, "tvdb", c, "/search", q, &search); e != nil {
		return nil, e
	}
	if search.Status != "success" {
		return nil, &providerError{Code: "tvdb_invalid_response"}
	}
	ids := map[int64]bool{}
	for _, row := range search.Data {
		if row.Type != "" && row.Type != t {
			continue
		}
		matches := normalizedTitle(row.Name) == normalizedTitle(g.Title)
		for _, name := range row.Translations {
			matches = matches || normalizedTitle(name) == normalizedTitle(g.Title)
		}
		id, e := strconv.ParseInt(row.ID, 10, 64)
		if e == nil && id > 0 && matches && (g.Year == "" || row.Year == g.Year) {
			ids[id] = true
		}
	}
	if len(ids) != 1 {
		return nil, nil
	}
	var id int64
	for n := range ids {
		id = n
	}
	var detail struct {
		Status string `json:"status"`
		Data   struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Overview   string `json:"overview"`
			FirstAired string `json:"firstAired"`
			Releases   []struct {
				Date string `json:"date"`
			} `json:"releases"`
			Genres []struct {
				Name string `json:"name"`
			} `json:"genres"`
		} `json:"data"`
	}
	if e := api.externalGet(ctx, "tvdb", c, "/"+map[string]string{"movie": "movies", "tv": "series"}[kind]+"/"+strconv.FormatInt(id, 10)+"/extended", nil, &detail); e != nil {
		return nil, e
	}
	if detail.Status != "success" || detail.Data.ID != id || detail.Data.Name == "" {
		return nil, &providerError{Code: "tvdb_invalid_response"}
	}
	doc := metadataDocument{ID: id, Title: detail.Data.Name, Overview: detail.Data.Overview, Source: "tvdb", FirstAirDate: detail.Data.FirstAired}
	if len(detail.Data.Releases) > 0 {
		doc.ReleaseDate = detail.Data.Releases[0].Date
	}
	for _, genre := range detail.Data.Genres {
		doc.Genres = append(doc.Genres, struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}{Name: genre.Name})
	}
	match := &providerMatch{Provider: "tvdb", Kind: kind, ID: id, Document: doc}
	if kind == "tv" && g.Season != nil && g.Episode != nil {
		var eps struct {
			Status string `json:"status"`
			Data   struct {
				Episodes []struct {
					ID       int64  `json:"id"`
					Name     string `json:"name"`
					Overview string `json:"overview"`
					Season   int    `json:"seasonNumber"`
					Number   int    `json:"number"`
				} `json:"episodes"`
			} `json:"data"`
		}
		e := api.externalGet(ctx, "tvdb", c, "/series/"+strconv.FormatInt(id, 10)+"/episodes/default", url.Values{"page": {"0"}, "season": {strconv.Itoa(*g.Season)}, "episodeNumber": {strconv.Itoa(*g.Episode)}}, &eps)
		if e != nil {
			return nil, e
		}
		for _, ep := range eps.Data.Episodes {
			if ep.Season == *g.Season && ep.Number == *g.Episode {
				match.Episode, _ = json.Marshal(map[string]any{"id": ep.ID, "name": ep.Name, "overview": ep.Overview, "season_number": ep.Season, "episode_number": ep.Number})
				break
			}
		}
	}
	return match, nil
}
func (api *mediaAPI) matchDouban(ctx context.Context, g mediaGuess, kind string) (*providerMatch, error) {
	// User-supplied gateway contract, documented in README. No built-in anonymous scraping endpoint.
	c := api.integrationSnapshot().douban
	var search struct {
		Subjects []struct {
			ID            string `json:"id"`
			Title         string `json:"title"`
			OriginalTitle string `json:"original_title"`
			Year          string `json:"year"`
			Type          string `json:"type"`
		} `json:"subjects"`
	}
	if e := api.externalGet(ctx, "douban", c, "/movie/search", url.Values{"q": {g.Title}, "count": {"50"}}, &search); e != nil {
		return nil, e
	}
	ids := map[int64]bool{}
	for _, row := range search.Subjects {
		id, e := strconv.ParseInt(row.ID, 10, 64)
		if e == nil && id > 0 && (row.Type == kind) && (g.Year == "" || row.Year == g.Year) && (normalizedTitle(row.Title) == normalizedTitle(g.Title) || normalizedTitle(row.OriginalTitle) == normalizedTitle(g.Title)) {
			ids[id] = true
		}
	}
	if len(ids) != 1 {
		return nil, nil
	}
	var id int64
	for n := range ids {
		id = n
	}
	var detail struct {
		ID      string   `json:"id"`
		Title   string   `json:"title"`
		Summary string   `json:"summary"`
		Year    string   `json:"year"`
		Type    string   `json:"type"`
		Genres  []string `json:"genres"`
	}
	if e := api.externalGet(ctx, "douban", c, "/movie/subject/"+strconv.FormatInt(id, 10), nil, &detail); e != nil {
		return nil, e
	}
	if detail.ID != strconv.FormatInt(id, 10) || detail.Title == "" || detail.Type != kind {
		return nil, &providerError{Code: "douban_invalid_response"}
	}
	doc := metadataDocument{ID: id, Title: detail.Title, Overview: detail.Summary, Source: "douban"}
	for _, name := range detail.Genres {
		doc.Genres = append(doc.Genres, struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}{Name: name})
	}
	return &providerMatch{Provider: "douban", Kind: kind, ID: id, Document: doc}, nil
}
func (api *mediaAPI) localNFO(ctx context.Context, id int64, filename string, g mediaGuess) (*providerMatch, error) {
	var storage string
	if e := api.db.QueryRow(ctx, `SELECT storage_kind FROM panelio_media.items WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&storage); e != nil {
		return nil, e
	}
	if storage != "local" {
		return nil, nil
	}
	names := []string{strings.TrimSuffix(filename, path.Ext(filename)) + ".nfo"}
	if g.Type != "tv" {
		names = append(names, path.Join(path.Dir(filename), "movie.nfo"))
	}
	for _, name := range names {
		if !validSourcePath(name) {
			continue
		}
		file, e := api.root.Open(name)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, &providerError{Code: "nfo_read_failed"}
		}
		b, e := io.ReadAll(io.LimitReader(file, 1<<20+1))
		file.Close()
		if e != nil || len(b) > 1<<20 {
			return nil, &providerError{Code: "nfo_invalid_response"}
		}
		match, e := parseLocalNFO(b, id, g)
		if e != nil {
			return nil, e
		}
		if match != nil {
			return match, nil
		}
	}
	return nil, nil
}
func parseLocalNFO(b []byte, id int64, g mediaGuess) (*providerMatch, error) {
	var n struct {
		XMLName   xml.Name
		Title     string   `xml:"title"`
		ShowTitle string   `xml:"showtitle"`
		Plot      string   `xml:"plot"`
		Year      string   `xml:"year"`
		Premiered string   `xml:"premiered"`
		Season    *int     `xml:"season"`
		Episode   *int     `xml:"episode"`
		Genres    []string `xml:"genre"`
		IDs       []struct {
			Type  string `xml:"type,attr"`
			Value string `xml:",chardata"`
		} `xml:"uniqueid"`
	}
	decoder := xml.NewDecoder(bytes.NewReader(b))
	for {
		token, e := decoder.Token()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return nil, &providerError{Code: "nfo_invalid_response"}
		}
		if _, ok := token.(xml.Directive); ok {
			return nil, &providerError{Code: "nfo_invalid_response"}
		}
	}
	if xml.Unmarshal(b, &n) != nil || strings.TrimSpace(n.Title) == "" || !allowedFilter(n.XMLName.Local, "movie", "episodedetails", "tvshow") {
		return nil, &providerError{Code: "nfo_invalid_response"}
	}
	kind := "movie"
	if n.XMLName.Local != "movie" {
		kind = "tv"
	}
	if kind != g.Type {
		return nil, nil
	}
	if g.Type == "tv" && (n.XMLName.Local != "episodedetails" || n.Season == nil || n.Episode == nil || g.Season == nil || g.Episode == nil || *n.Season != *g.Season || *n.Episode != *g.Episode) {
		return nil, nil
	}
	doc := metadataDocument{ID: id, Title: strings.TrimSpace(n.Title), Overview: n.Plot, ReleaseDate: n.Premiered, Source: "nfo", ExternalIDs: map[string]string{}}
	for _, entry := range n.IDs {
		if allowedFilter(entry.Type, "tmdb", "tvdb", "imdb", "douban") {
			doc.ExternalIDs[entry.Type] = strings.TrimSpace(entry.Value)
		}
	}
	for _, name := range n.Genres {
		doc.Genres = append(doc.Genres, struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		}{Name: name})
	}
	match := &providerMatch{Provider: "nfo", Kind: kind, ID: id, Document: doc}
	if n.XMLName.Local == "episodedetails" {
		match.Episode, _ = json.Marshal(map[string]any{"name": doc.Title, "overview": doc.Overview, "season_number": n.Season, "episode_number": n.Episode})
		if title := strings.TrimSpace(n.ShowTitle); title != "" {
			match.Document.Title = title
		} else if g.Title != "" {
			match.Document.Title = g.Title
		}
	}
	return match, nil
}
func (api *mediaAPI) autoMetadata(ctx context.Context, id int64, filename, libraryType string, providers []string) (mediaGuess, *providerMatch, error) {
	g := guessMedia(filename)
	if libraryType != "mixed" {
		g.Type = libraryType
	}
	var firstErr error
	for _, provider := range providers {
		if e := ctx.Err(); e != nil {
			return g, nil, e
		}
		if err := observeScrape(ctx, "searching", provider, ""); err != nil {
			return g, nil, err
		}
		var result *providerMatch
		var e error
		if provider == "nfo" {
			result, e = api.localNFO(ctx, id, filename, g)
		} else if provider == "tmdb" {
			tmdbID, err := api.searchMetadata(ctx, g, g.Type)
			e = err
			kind := g.Type
			if e == nil && libraryType == "mixed" && g.Type == "movie" {
				tvID, err := api.searchMetadata(ctx, g, "tv")
				e = err
				if tvID > 0 {
					if tmdbID > 0 {
						tmdbID = 0
					} else {
						kind = "tv"
						tmdbID = tvID
					}
				}
			}
			if e == nil && tmdbID > 0 {
				if err := observeScrape(ctx, "loading", provider, ""); err != nil {
					return g, nil, err
				}
				var doc metadataDocument
				doc, e = api.loadMetadata(ctx, kind, tmdbID)
				result = &providerMatch{Provider: "tmdb", ID: tmdbID, Kind: kind, Document: doc}
				if e == nil && kind == "tv" && g.Season != nil && g.Episode != nil {
					result.Episode, e = api.loadEpisode(ctx, tmdbID, *g.Season, *g.Episode)
				}
			}
		} else {
			result, e = api.matchExternal(ctx, provider, g, g.Type)
			if e == nil && libraryType == "mixed" && g.Type == "movie" {
				tv, err := api.matchExternal(ctx, provider, g, "tv")
				e = err
				if tv != nil {
					if result != nil {
						result = nil
					} else {
						result = tv
					}
				}
			}
		}
		if e != nil {
			if err := observeScrape(ctx, "provider_failed", provider, scrapeErrorCode(e)); err != nil {
				return g, nil, err
			}
			if firstErr == nil {
				firstErr = e
			}
			continue
		}
		if result != nil {
			result.Document.Source = provider
			return g, result, nil
		}
		if err := observeScrape(ctx, "no_unique_match", provider, ""); err != nil {
			return g, nil, err
		}
	}
	return g, nil, firstErr
}
