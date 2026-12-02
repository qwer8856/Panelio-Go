package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

type probeFile struct {
	id, size                              int64
	kind, relative, remote, md5, snapshot string
	modified                              time.Time
}

func (api *mediaAPI) probeFile(ctx context.Context, id int64) (probeFile, error) {
	f := probeFile{id: id}
	err := api.db.QueryRow(ctx, `SELECT storage_kind,relative_path,coalesce(remote_file_id,''),remote_md5,size_bytes,modified_at FROM panelio_media.items i WHERE server_id=$1 AND id=$2 AND available AND EXISTS(SELECT 1 FROM panelio_media.source_entries e JOIN panelio_media.sources s ON s.server_id=e.server_id AND s.id=e.source_id JOIN panelio_media.libraries l ON l.server_id=s.server_id AND l.id=s.library_id WHERE e.server_id=i.server_id AND e.item_id=i.id AND s.enabled AND l.enabled)`, api.serverID, id).Scan(&f.kind, &f.relative, &f.remote, &f.md5, &f.size, &f.modified)
	f.snapshot = cacheKey(fmt.Sprintf("%d:%d:%s:%s:%s", id, f.size, f.modified.UTC().Format(time.RFC3339Nano), f.remote, f.md5))
	return f, err
}
func (api *mediaAPI) enqueueProbe(ctx context.Context, id int64, force bool) error {
	config, _, err := api.playbackConfig(ctx)
	if err != nil {
		return err
	}
	if !config.ProbeEnabled {
		return &providerError{Code: "media_probe_disabled"}
	}
	file, err := api.probeFile(ctx, id)
	if err != nil {
		return err
	}
	_, err = api.db.Exec(ctx, `INSERT INTO panelio_media.media_probe_jobs(server_id,item_id,snapshot) VALUES($1,$2,$3)
 ON CONFLICT(server_id,item_id) DO UPDATE SET snapshot=EXCLUDED.snapshot,status='queued',owner_token=NULL,lease_until=NULL,attempts=0,result_code='',updated_at=clock_timestamp()
 WHERE media_probe_jobs.snapshot<>EXCLUDED.snapshot OR ($4 AND media_probe_jobs.status NOT IN ('queued','running'))`, api.serverID, id, file.snapshot, force)
	return err
}
func (api *mediaAPI) autoProbe(ctx context.Context, id int64) {
	config, _, err := api.playbackConfig(ctx)
	if err == nil && config.ProbeEnabled && config.ProbeOnPlay {
		_ = api.enqueueProbe(ctx, id, false)
	}
}
func (api *mediaAPI) requestProbe(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Force bool `json:"force"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	err := api.enqueueProbe(r.Context(), id, input.Force)
	var provider *providerError
	if errors.As(err, &provider) {
		writeError(w, 409, provider.Code)
		return
	}
	if catalogError(w, err) {
		return
	}
	writeJSON(w, 202, map[string]any{"queued": true, "item_id": id})
}
func (api *mediaAPI) probeStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	if _, err := api.probeFile(r.Context(), id); catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(r.Context(), `SELECT i.id,i.duration_ms,i.media_streams,i.probed_at,coalesce(j.status,'never') AS probe_status,coalesce(j.result_code,'') AS result_code,j.updated_at FROM panelio_media.items i LEFT JOIN panelio_media.media_probe_jobs j ON j.server_id=i.server_id AND j.item_id=i.id WHERE i.server_id=$1 AND i.id=$2`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowToMap)
	if !catalogError(w, err) {
		if len(items) == 0 {
			writeError(w, 404, "media_unavailable")
			return
		}
		writeJSON(w, 200, items[0])
	}
}

type limitedProbeOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedProbeOutput) Bytes() []byte { return b.buffer.Bytes() }
func (b *limitedProbeOutput) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.limit {
		return 0, errors.New("probe output too large")
	}
	return b.buffer.Write(p)
}
func decodeProbe(data []byte) (int64, []map[string]any, error) {
	var raw struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Index      int    `json:"index"`
			Type       string `json:"codec_type"`
			Codec      string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			Bitrate    string `json:"bit_rate"`
			Channels   int    `json:"channels"`
			SampleRate string `json:"sample_rate"`
			Tags       struct {
				Language string `json:"language"`
			} `json:"tags"`
			Disposition struct {
				Default int `json:"default"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if json.Unmarshal(data, &raw) != nil || len(raw.Streams) == 0 || len(raw.Streams) > 128 {
		return 0, nil, errors.New("invalid probe output")
	}
	seconds, err := strconv.ParseFloat(raw.Format.Duration, 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 365*86400 {
		return 0, nil, errors.New("invalid media duration")
	}
	streams := []map[string]any{}
	for _, stream := range raw.Streams {
		kind := map[string]string{"video": "Video", "audio": "Audio", "subtitle": "Subtitle"}[stream.Type]
		if kind == "" {
			continue
		}
		if stream.Width < 0 || stream.Width > 32768 || stream.Height < 0 || stream.Height > 32768 {
			return 0, nil, errors.New("invalid dimensions")
		}
		entry := map[string]any{"Index": stream.Index, "Type": kind, "Codec": safeLogText(stream.Codec, 40), "IsDefault": stream.Disposition.Default != 0, "IsExternal": false}
		if kind == "Video" {
			entry["Width"] = stream.Width
			entry["Height"] = stream.Height
		}
		if kind == "Audio" {
			entry["Channels"] = stream.Channels
			if rate, e := strconv.Atoi(stream.SampleRate); e == nil {
				entry["SampleRate"] = rate
			}
		}
		if bitrate, e := strconv.ParseInt(stream.Bitrate, 10, 64); e == nil && bitrate >= 0 {
			entry["BitRate"] = bitrate
		}
		if stream.Tags.Language != "" {
			entry["Language"] = safeLogText(stream.Tags.Language, 24)
		}
		streams = append(streams, entry)
	}
	if len(streams) == 0 {
		return 0, nil, errors.New("no supported streams")
	}
	return int64(seconds * 1000), streams, nil
}
func (api *mediaAPI) executeProbe(ctx context.Context, file probeFile, config playbackSettings) (int64, []map[string]any, error) {
	command := api.probeCommand
	if command == "" {
		command = "ffprobe"
	}
	args := []string{"-v", "error", "-probesize", "8388608", "-analyzeduration", "5000000", "-format_whitelist", "mov,matroska,webm,avi,mpegts,mpeg,flv,ogg,asf", "-show_format", "-show_streams", "-of", "json"}
	var input string
	var extra []*os.File
	var closeInput func()
	if file.kind == "local" {
		f, err := api.root.Open(file.relative)
		if err != nil {
			return 0, nil, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return 0, nil, errors.New("local media unavailable")
		}
		extra = []*os.File{f}
		input = "/proc/self/fd/3"
		args = append(args, "-protocol_whitelist", "file,pipe")
		closeInput = func() { f.Close() }
	} else {
		url, close, err := api.probeDriveProxy(ctx, file, config)
		if err != nil {
			return 0, nil, err
		}
		input = url
		closeInput = close
		args = append(args, "-protocol_whitelist", "http,tcp")
	}
	defer closeInput()
	args = append(args, input)
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.ExtraFiles = extra
	stdout := &limitedProbeOutput{limit: 1 << 20}
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return 0, nil, err
	}
	return decodeProbe(stdout.Bytes())
}
func (api *mediaAPI) probeDriveProxy(ctx context.Context, file probeFile, config playbackSettings) (string, func(), error) {
	runtime := api.integrationSnapshot()
	if runtime.drive == nil || !runtime.drive.enabled() {
		return "", nil, errors.New("drive unavailable")
	}
	remote, err := runtime.drive.getFile(ctx, file.remote)
	if err != nil {
		return "", nil, err
	}
	if remote.Size != file.size || (file.md5 != "" && remote.MD5 != "" && !strings.EqualFold(file.md5, remote.MD5)) {
		return "", nil, errors.New("remote file changed")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	token := "/" + randomID()
	var readBytes atomic.Int64
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != token || (r.Method != "GET" && r.Method != "HEAD") {
			http.NotFound(w, r)
			return
		}
		start, end := int64(0), remote.Size-1
		if value := r.Header.Get("Range"); value != "" {
			var err error
			start, end, err = parseSingleRange(value, remote.Size)
			if err != nil {
				w.WriteHeader(416)
				return
			}
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", mediaContentTypes[strings.ToLower(path.Ext(remote.Name))])
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, remote.Size))
			w.WriteHeader(206)
		}
		if r.Method == "HEAD" {
			return
		}
		for offset := start; offset <= end; {
			chunkEnd := min(end, (offset/(8<<20)+1)*(8<<20)-1)
			charged := min(remote.Size, (offset/(8<<20)+1)*(8<<20)) - (offset/(8<<20))*(8<<20)
			if readBytes.Add(charged) > 64<<20 {
				return
			}
			body, err := api.driveRange(ctx, runtime.drive, remote, offset, chunkEnd, config)
			if err != nil {
				return
			}
			_, err = io.CopyN(w, body, chunkEnd-offset+1)
			body.Close()
			if err != nil {
				return
			}
			offset = chunkEnd + 1
		}
	})}
	go server.Serve(listener)
	return "http://" + listener.Addr().String() + token, func() { server.Close() }, nil
}
func (api *mediaAPI) runMediaProbe(parent context.Context) error {
	config, _, err := api.playbackConfig(parent)
	if err != nil || !config.ProbeEnabled {
		return err
	}
	ctx, cancel := databaseContext(parent)
	tx, err := api.db.Begin(ctx)
	if err != nil {
		cancel()
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var serverID int64
	err = tx.QueryRow(ctx, `SELECT id FROM panelio_media.servers WHERE id=$1 FOR UPDATE`, api.serverID).Scan(&serverID)
	if err != nil {
		cancel()
		return err
	}
	var active int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM panelio_media.media_probe_jobs WHERE server_id=$1 AND status='running' AND lease_until>clock_timestamp()`, api.serverID).Scan(&active)
	if err != nil || active >= config.ProbeConcurrency {
		cancel()
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.media_probe_jobs SET status='failed',result_code='probe_interrupted',owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND status='running' AND lease_until<=clock_timestamp() AND attempts>=3`, api.serverID)
	if err != nil {
		cancel()
		return err
	}
	var itemID int64
	var snapshot string
	err = tx.QueryRow(ctx, `SELECT item_id,snapshot FROM panelio_media.media_probe_jobs WHERE server_id=$1 AND (status='queued' OR (status='running' AND lease_until<=clock_timestamp())) AND attempts<3 ORDER BY updated_at LIMIT 1 FOR UPDATE SKIP LOCKED`, api.serverID).Scan(&itemID, &snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		cancel()
		return nil
	}
	if err != nil {
		cancel()
		return err
	}
	owner := randomID()
	_, err = tx.Exec(ctx, `UPDATE panelio_media.media_probe_jobs SET status='running',owner_token=$3,lease_until=clock_timestamp()+interval '90 seconds',attempts=attempts+1,updated_at=clock_timestamp() WHERE server_id=$1 AND item_id=$2`, api.serverID, itemID, owner)
	if err == nil {
		err = tx.Commit(ctx)
	}
	cancel()
	if err != nil {
		return err
	}
	probeCtx, stop := context.WithTimeout(parent, time.Duration(config.ProbeTimeoutSeconds)*time.Second)
	file, err := api.probeFile(probeCtx, itemID)
	var duration int64
	var streams []map[string]any
	if err == nil && file.snapshot == snapshot {
		duration, streams, err = api.executeProbe(probeCtx, file, config)
	} else if err == nil {
		err = errors.New("media changed")
	}
	timedOut := errors.Is(probeCtx.Err(), context.DeadlineExceeded)
	stop()
	finishCtx, done := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer done()
	status, code := "completed", "completed"
	if err != nil {
		status, code = "failed", "probe_failed"
		if errors.Is(err, context.DeadlineExceeded) || timedOut {
			code = "probe_timeout"
		}
		api.recordSystemLog(finishCtx, "warning", "media_probe", code)
	}
	finish, dbErr := api.db.Begin(finishCtx)
	if dbErr != nil {
		return dbErr
	}
	defer finish.Rollback(finishCtx)
	var stored string
	dbErr = finish.QueryRow(finishCtx, `SELECT snapshot FROM panelio_media.media_probe_jobs WHERE server_id=$1 AND item_id=$2 AND owner_token=$3 AND status='running' FOR UPDATE`, api.serverID, itemID, owner).Scan(&stored)
	if errors.Is(dbErr, pgx.ErrNoRows) {
		return nil
	}
	if dbErr != nil {
		return dbErr
	}
	if err == nil {
		current, e := api.probeFile(finishCtx, itemID)
		if e != nil || current.snapshot != snapshot {
			status, code = "stale", "file_changed"
		} else {
			data, _ := json.Marshal(streams)
			tag, e := finish.Exec(finishCtx, `UPDATE panelio_media.items SET duration_ms=$3,media_streams=$4,probed_at=clock_timestamp() WHERE server_id=$1 AND id=$2 AND size_bytes=$5 AND modified_at=$6 AND remote_md5=$7 AND coalesce(remote_file_id,'')=$8`, api.serverID, itemID, duration, data, file.size, file.modified, file.md5, file.remote)
			dbErr = e
			if e == nil && tag.RowsAffected() != 1 {
				status, code = "stale", "file_changed"
			}
		}
	}
	if dbErr == nil {
		_, dbErr = finish.Exec(finishCtx, `UPDATE panelio_media.media_probe_jobs SET status=$4,result_code=$5,owner_token=NULL,lease_until=NULL,updated_at=clock_timestamp() WHERE server_id=$1 AND item_id=$2 AND owner_token=$3`, api.serverID, itemID, owner, status, code)
	}
	if dbErr != nil {
		return dbErr
	}
	return finish.Commit(finishCtx)
}
func (api *mediaAPI) cleanupPlaybackCaches(ctx context.Context) error {
	config, _, err := api.playbackConfig(ctx)
	if err != nil {
		return err
	}
	api.cacheMu.Lock()
	defer api.cacheMu.Unlock()
	for _, setting := range []struct {
		kind string
		max  int64
		ttl  time.Duration
	}{{"vfs", config.VFSMaxMB << 20, time.Duration(config.VFSTTLHours) * time.Hour}, {"images", config.ImageMaxMB << 20, time.Duration(config.ImageTTLDays) * 24 * time.Hour}} {
		unlock, lockErr := api.lockDiskCache(ctx, setting.kind)
		if lockErr != nil {
			continue
		}
		root, e := api.cacheDir(setting.kind)
		if e != nil {
			unlock()
			continue
		}
		entries, e := cacheEntries(root)
		if e != nil {
			root.Close()
			unlock()
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].modified.Before(entries[j].modified) })
		var total int64
		for _, entry := range entries {
			total += entry.size
		}
		for _, entry := range entries {
			if time.Since(entry.modified) > setting.ttl || total > setting.max {
				if root.Remove(entry.name) == nil {
					total -= entry.size
				}
			}
		}
		root.Close()
		unlock()
	}
	return nil
}
