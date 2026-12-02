package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type playbackSettings struct {
	ListenPort          int    `json:"listen_port"`
	PublicURL           string `json:"public_url"`
	VFSEnabled          bool   `json:"vfs_enabled"`
	VFSMaxMB            int64  `json:"vfs_max_mb"`
	VFSTTLHours         int    `json:"vfs_ttl_hours"`
	ImageEnabled        bool   `json:"image_enabled"`
	ImageMaxMB          int64  `json:"image_max_mb"`
	ImageTTLDays        int    `json:"image_ttl_days"`
	ProbeEnabled        bool   `json:"probe_enabled"`
	ProbeOnPlay         bool   `json:"probe_on_play"`
	ProbeConcurrency    int    `json:"probe_concurrency"`
	ProbeTimeoutSeconds int    `json:"probe_timeout_seconds"`
}

func defaultPlaybackSettings() playbackSettings {
	return playbackSettings{VFSMaxMB: 1024, VFSTTLHours: 24, ImageEnabled: true, ImageMaxMB: 256, ImageTTLDays: 30, ProbeOnPlay: true, ProbeConcurrency: 1, ProbeTimeoutSeconds: 30}
}
func validPlaybackSettings(c playbackSettings) bool {
	return (c.ListenPort == 0 || (c.ListenPort >= 1024 && c.ListenPort <= 65535)) && validPlaybackPublicURL(c.PublicURL) && c.VFSMaxMB >= 64 && c.VFSMaxMB <= 1048576 && c.VFSTTLHours >= 1 && c.VFSTTLHours <= 8760 && c.ImageMaxMB >= 16 && c.ImageMaxMB <= 10240 && c.ImageTTLDays >= 1 && c.ImageTTLDays <= 365 && c.ProbeConcurrency >= 1 && c.ProbeConcurrency <= 4 && c.ProbeTimeoutSeconds >= 5 && c.ProbeTimeoutSeconds <= 60
}
func (api *mediaAPI) playbackConfig(ctx context.Context) (playbackSettings, int64, error) {
	c := defaultPlaybackSettings()
	rev, err := api.readModule(ctx, "playback", &c)
	return c, rev, err
}
func cacheKey(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func (api *mediaAPI) lockDiskCache(ctx context.Context, kind string) (func(), error) {
	if api.db == nil {
		return func() {}, nil
	}
	lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	tx, err := api.db.Begin(lockCtx)
	if err != nil {
		cancel()
		return nil, err
	}
	_, err = tx.Exec(lockCtx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, fmt.Sprintf("playback-cache:%d:%s:%s", api.serverID, api.cacheRoot, kind))
	if err != nil {
		tx.Rollback(lockCtx)
		cancel()
		return nil, err
	}
	return func() {
		release, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		tx.Rollback(release)
		cancel()
	}, nil
}

var diskCacheName = regexp.MustCompile(`^[a-f0-9]{64}$`)

type cacheEntry struct {
	name     string
	size     int64
	modified time.Time
}

func (api *mediaAPI) cacheDir(kind string) (*os.Root, error) {
	if api.cacheRoot == "" || !allowedFilter(kind, "vfs", "images") {
		return nil, errors.New("cache directory unavailable")
	}
	// Cache paths are isolated by server; published names are atomic and contain no credentials.
	directory := filepath.Join(api.cacheRoot, "server-"+strconv.FormatInt(api.serverID, 10), kind)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	return os.OpenRoot(directory)
}
func (api *mediaAPI) cacheWritable(kind string) error {
	root, err := api.cacheDir(kind)
	if err != nil {
		return err
	}
	defer root.Close()
	name := "check-" + randomID()
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	file.Close()
	return root.Remove(name)
}
func cacheEntries(root *os.Root) ([]cacheEntry, error) {
	file, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := file.ReadDir(-1)
	file.Close()
	if err != nil {
		return nil, err
	}
	out := []cacheEntry{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "tmp-") && entry.Type().IsRegular() {
			if info, e := entry.Info(); e == nil && time.Since(info.ModTime()) > time.Hour {
				_ = root.Remove(entry.Name())
			}
			continue
		}
		if !diskCacheName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() {
			out = append(out, cacheEntry{entry.Name(), info.Size(), info.ModTime()})
		}
	}
	return out, nil
}
func (api *mediaAPI) readDiskCache(kind, key string, ttl time.Duration) ([]byte, bool) {
	root, err := api.cacheDir(kind)
	if err != nil {
		return nil, false
	}
	defer root.Close()
	f, err := root.Open(key)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 || time.Since(info.ModTime()) > ttl {
		_ = root.Remove(key)
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, false
	}
	return data, true
}
func (api *mediaAPI) writeDiskCache(kind, key string, data []byte, budget int64, ttl time.Duration) error {
	if !diskCacheName.MatchString(key) || len(data) == 0 || int64(len(data)) > budget || len(data) > 8<<20 {
		return errors.New("cache entry too large")
	}
	api.cacheMu.Lock()
	defer api.cacheMu.Unlock()
	unlock, err := api.lockDiskCache(context.Background(), kind)
	if err != nil {
		return err
	}
	defer unlock()
	root, err := api.cacheDir(kind)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := cacheEntries(root)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].modified.Before(entries[j].modified) })
	total := int64(len(data))
	for _, entry := range entries {
		if entry.name != key {
			total += entry.size
		}
	}
	for _, entry := range entries {
		if entry.name == key {
			continue
		}
		if time.Since(entry.modified) > ttl || total > budget {
			if root.Remove(entry.name) == nil {
				total -= entry.size
			}
		}
	}
	if total > budget {
		return errors.New("cache quota unavailable")
	}
	temp := "tmp-" + randomID()
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return root.Rename(temp, key)
}
func (api *mediaAPI) cacheUsage(kind string) (int64, int, error) {
	root, err := api.cacheDir(kind)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	entries, err := cacheEntries(root)
	var size int64
	for _, entry := range entries {
		size += entry.size
	}
	return size, len(entries), err
}
func (api *mediaAPI) cacheStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	config, revision, err := api.playbackConfig(r.Context())
	if catalogError(w, err) {
		return
	}
	entries := map[string]any{}
	for _, kind := range []string{"vfs", "images"} {
		size, count, e := api.cacheUsage(kind)
		entries[kind] = map[string]any{"size_bytes": size, "entries": count, "available": e == nil && api.cacheWritable(kind) == nil}
	}
	var probes []map[string]any
	rows, err := api.db.Query(r.Context(), `SELECT status,count(*) AS count FROM panelio_media.media_probe_jobs WHERE server_id=$1 GROUP BY status`, api.serverID)
	if catalogError(w, err) {
		return
	}
	probes, err = pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 200, map[string]any{"settings": savedModule{revision, config}, "listener": api.listenerStatus(config), "cache": entries, "probe_jobs": probes, "cache_root": api.cacheRoot, "vfs_chunk_bytes": 8 << 20, "vfs_hits": api.cacheHits.Load(), "vfs_misses": api.cacheMisses.Load()})
}
func (api *mediaAPI) clearPlaybackCache(w http.ResponseWriter, r *http.Request, user mediaUser) {
	kind := r.PathValue("kind")
	if !allowedFilter(kind, "vfs", "images") {
		writeError(w, 400, "invalid_cache_kind")
		return
	}
	api.cacheMu.Lock()
	defer api.cacheMu.Unlock()
	unlock, lockErr := api.lockDiskCache(r.Context(), kind)
	if lockErr != nil {
		writeError(w, 503, "cache_busy")
		return
	}
	defer unlock()
	root, err := api.cacheDir(kind)
	if err != nil {
		writeError(w, 409, "cache_directory_unavailable")
		return
	}
	defer root.Close()
	entries, err := cacheEntries(root)
	if catalogError(w, err) {
		return
	}
	removed := 0
	for _, entry := range entries {
		if root.Remove(entry.name) == nil {
			removed++
		}
	}
	api.recordSystemLog(r.Context(), "info", "playback_cache", "cache_cleared")
	writeJSON(w, 200, map[string]any{"removed": removed})
}
func (api *mediaAPI) driveRange(ctx context.Context, drive *driveClient, file driveFile, start, end int64, config playbackSettings) (io.ReadCloser, error) {
	if !config.VFSEnabled || api.cacheRoot == "" {
		return drive.downloadRange(ctx, file.ID, start, end, file.Size)
	}
	chunkStart := start / (8 << 20) * (8 << 20)
	chunkEnd := min(file.Size-1, chunkStart+(8<<20)-1)
	// Callers cap their reads at aligned chunk boundaries.
	if end > chunkEnd {
		return drive.downloadRange(ctx, file.ID, start, end, file.Size)
	}
	key := cacheKey(fmt.Sprintf("%s:%d:%s:%s:%d", file.ID, file.Size, file.Modified, file.MD5, chunkStart))
	ttl := time.Duration(config.VFSTTLHours) * time.Hour
	if data, hit := api.readDiskCache("vfs", key, ttl); hit && int64(len(data)) == chunkEnd-chunkStart+1 {
		api.cacheHits.Add(1)
		return io.NopCloser(bytes.NewReader(data[start-chunkStart : end-chunkStart+1])), nil
	}
	result, err, _ := api.cacheFetch.Do("vfs:"+key, func() (any, error) {
		if data, hit := api.readDiskCache("vfs", key, ttl); hit && int64(len(data)) == chunkEnd-chunkStart+1 {
			return data, nil
		}
		body, err := drive.downloadRange(ctx, file.ID, chunkStart, chunkEnd, file.Size)
		if err != nil {
			return nil, err
		}
		defer body.Close()
		data, err := io.ReadAll(io.LimitReader(body, (8<<20)+1))
		if err != nil || int64(len(data)) != chunkEnd-chunkStart+1 {
			return nil, errors.New("incomplete upstream range")
		}
		api.cacheMisses.Add(1)
		if api.writeDiskCache("vfs", key, data, config.VFSMaxMB<<20, ttl) == nil && api.db != nil {
			_, _ = api.db.Exec(ctx, `INSERT INTO panelio_media.cached_media_items(server_id,item_id,cache_key,expires_at) SELECT server_id,id,$3,clock_timestamp()+$4*interval '1 second' FROM panelio_media.items WHERE server_id=$1 AND remote_file_id=$2 ON CONFLICT(server_id,item_id) DO UPDATE SET cache_key=EXCLUDED.cache_key,expires_at=EXCLUDED.expires_at`, api.serverID, file.ID, key, ttl.Seconds())
		}
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	data := result.([]byte)
	return io.NopCloser(bytes.NewReader(data[start-chunkStart : end-chunkStart+1])), nil
}
func (api *mediaAPI) tmdbImage(w http.ResponseWriter, r *http.Request, user mediaUser) {
	api.serveTMDBImage(w, r, r.PathValue("size"), "/"+r.PathValue("name"))
}
func (api *mediaAPI) serveTMDBImage(w http.ResponseWriter, r *http.Request, size, name string) {
	if !allowedFilter(size, "w185", "w342", "w500", "w780", "original") || !picturePattern.MatchString(name) {
		writeError(w, 400, "invalid_image_path")
		return
	}
	config, _, err := api.playbackConfig(r.Context())
	if catalogError(w, err) {
		return
	}
	key := cacheKey(size + name)
	ttl := time.Duration(config.ImageTTLDays) * 24 * time.Hour
	var data []byte
	hit := false
	if config.ImageEnabled {
		data, hit = api.readDiskCache("images", key, ttl)
	}
	if !hit {
		value, e, _ := api.cacheFetch.Do("image:"+key, func() (any, error) {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			request, e := http.NewRequestWithContext(ctx, "GET", "https://image.tmdb.org/t/p/"+size+name, nil)
			if e != nil {
				return nil, e
			}
			client := api.imageHTTP
			if client == nil {
				client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			}
			response, e := client.Do(request)
			if e != nil {
				return nil, e
			}
			defer response.Body.Close()
			if response.StatusCode != 200 {
				return nil, errors.New("image unavailable")
			}
			data, e := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
			if e != nil || len(data) > 8<<20 || !strings.HasPrefix(http.DetectContentType(data), "image/") {
				return nil, errors.New("invalid image data")
			}
			if config.ImageEnabled {
				_ = api.writeDiskCache("images", key, data, config.ImageMaxMB<<20, ttl)
			}
			return data, nil
		})
		if e != nil {
			writeError(w, 502, "image_upstream_unavailable")
			return
		}
		data = value.([]byte)
	}
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Panelio-Cache", map[bool]string{true: "HIT", false: "MISS"}[hit])
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
