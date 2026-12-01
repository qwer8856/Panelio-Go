package main

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const transferChunkSize int64 = 8 << 20
const maxQBFilesPerPoll = 500

type storageJob struct {
	ID, Size, Offset, SourceModifiedNS                                                                  int64
	Kind, SourceKey, GoogleFileID, SourcePath, TargetPath, FileName, ParentID, MD5, ResultFileID, Owner string
	UploadSession                                                                                       []byte
	Attempts                                                                                            int
	TargetRelativePath                                                                                  string
}

func (api *mediaAPI) enqueueCompletedQBFiles(parent context.Context) error {
	if api.integrationRuntime.Load() != nil {
		if err := api.refreshIntegrationConfig(parent); err != nil {
			return err
		}
	}
	runtime := api.integrationSnapshot()
	if runtime.qb == nil || !runtime.qb.enabled() || runtime.qbRoot == nil || runtime.drive == nil || !runtime.drive.enabled() {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	torrents, err := runtime.qb.completed(ctx)
	if err != nil {
		return err
	}
	var actor int64
	if err = api.db.QueryRow(ctx, `SELECT id FROM panelio_media.users WHERE server_id=$1 AND is_admin AND NOT disabled ORDER BY id LIMIT 1`, api.serverID).Scan(&actor); errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	created := 0
	for _, torrent := range torrents {
		if created >= maxQBFilesPerPoll {
			return nil
		}
		rel, err := qbTorrentPath(runtime.config.qbRoot, torrent)
		if err != nil {
			continue
		}
		info, err := runtime.qbRoot.Stat(rel)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() {
			if info.Size() > 0 {
				inserted, err := api.enqueueQBFileWithRuntime(ctx, actor, torrent, rel, info, runtime)
				if err != nil {
					return err
				}
				if inserted {
					created++
				}
			}
			continue
		}
		if !info.IsDir() {
			continue
		}
		dir, err := runtime.qbRoot.OpenRoot(rel)
		if err != nil {
			continue
		}
		walkErr := fs.WalkDir(dir.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			full := path.Join(rel, name)
			info, err := runtime.qbRoot.Stat(full)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if info.Size() <= 0 {
				return nil
			}
			inserted, err := api.enqueueQBFileWithRuntime(ctx, actor, torrent, full, info, runtime)
			if err != nil {
				return err
			}
			if inserted {
				created++
			}
			if created >= maxQBFilesPerPoll {
				return errStopQBWalk
			}
			return err
		})
		dir.Close()
		if errors.Is(walkErr, errStopQBWalk) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
	}
	return nil
}

var errStopQBWalk = errors.New("qBittorrent file enqueue limit reached")

func (api *mediaAPI) enqueueQBFile(ctx context.Context, actor int64, torrent qbTorrent, relative string, info os.FileInfo) (bool, error) {
	runtime := api.integrationSnapshot()
	return api.enqueueQBFileWithRuntime(ctx, actor, torrent, relative, info, runtime)
}

func (api *mediaAPI) enqueueQBFileWithRuntime(ctx context.Context, actor int64, torrent qbTorrent, relative string, info os.FileInfo, runtime integrationRuntime) (bool, error) {
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<50 || !validTransferPath(relative) {
		return false, nil
	}
	sourceKey := strings.ToLower(torrent.Hash) + ":" + relative
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var revision int64
	if err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR SHARE`, api.serverID).Scan(&revision); err != nil {
		return false, err
	}
	if revision != runtime.revision {
		return false, errors.New("storage configuration changed during qB polling")
	}
	tag, err := tx.Exec(ctx, `INSERT INTO panelio_media.storage_jobs(server_id,kind,source_key,source_relative_path,file_name,google_parent_id,size_bytes,source_modified_ns,requested_by)
		VALUES($1,'qb_upload',$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(server_id,kind,source_key) DO NOTHING`, api.serverID, sourceKey, relative, path.Base(relative), runtime.drive.folderID, info.Size(), info.ModTime().UnixNano(), actor)
	if err == nil {
		err = tx.Commit(ctx)
	}
	return err == nil && tag.RowsAffected() == 1, err
}
func (api *mediaAPI) claimStorageJob(parent context.Context) (*storageJob, error) {
	ctx, cancel := databaseContext(parent)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var job storageJob
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('storage-claim:'||$1::bigint::text,0))`, api.serverID); err != nil {
		return nil, err
	}
	var settings []byte
	err = tx.QueryRow(ctx, `SELECT data FROM panelio_media.module_settings WHERE server_id=$1 AND module='upload'`, api.serverID).Scan(&settings)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	limit := decodeOrganized(settings).Concurrency
	var uploading, legacy int
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE kind='organized_upload'),count(*) FILTER(WHERE kind<>'organized_upload') FROM panelio_media.storage_jobs WHERE server_id=$1 AND status='running' AND lease_until>clock_timestamp()`, api.serverID).Scan(&uploading, &legacy)
	if err != nil {
		return nil, err
	}
	err = tx.QueryRow(ctx, `SELECT id,kind,source_key,google_file_id,source_relative_path,destination_relative_path,file_name,google_parent_id,size_bytes,source_modified_ns,md5_checksum,offset_bytes,upload_session,result_file_id,attempts,target_relative_path
		FROM panelio_media.storage_jobs WHERE server_id=$1 AND ((status='queued' AND available_at<=clock_timestamp()) OR (status='running' AND lease_until<=clock_timestamp()))
		AND ((kind='organized_upload' AND $2::integer<$3::integer) OR (kind<>'organized_upload' AND $4<2))
		ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`, api.serverID, uploading, limit, legacy).Scan(&job.ID, &job.Kind, &job.SourceKey, &job.GoogleFileID, &job.SourcePath, &job.TargetPath, &job.FileName, &job.ParentID, &job.Size, &job.SourceModifiedNS, &job.MD5, &job.Offset, &job.UploadSession, &job.ResultFileID, &job.Attempts, &job.TargetRelativePath)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if job.Attempts >= 8 {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.storage_jobs SET status='failed',result_code='worker_interrupted',finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2`, api.serverID, job.ID)
		if err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	job.Owner = randomID()
	job.Attempts++
	_, err = tx.Exec(ctx, `UPDATE panelio_media.storage_jobs SET status='running',owner_token=$3,attempts=$4,started_at=coalesce(started_at,clock_timestamp()),lease_until=clock_timestamp()+interval '30 seconds' WHERE server_id=$1 AND id=$2`, api.serverID, job.ID, job.Owner, job.Attempts)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &job, nil
}
func (api *mediaAPI) storageOwned(ctx context.Context, tx pgx.Tx, job *storageJob) error {
	var id int64
	return tx.QueryRow(ctx, `SELECT id FROM panelio_media.storage_jobs WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp() FOR UPDATE`, api.serverID, job.ID, job.Owner).Scan(&id)
}

func (api *mediaAPI) cleanupCancelledDownload(jobID int64, target string) {
	if api.transferRoot == nil || !validTransferPath(target) {
		return
	}
	partial := fmt.Sprintf("%s.panelio-part-%d", target, jobID)
	if err := api.transferRoot.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("cancelled transfer partial cleanup failed")
	}
}

func (api *mediaAPI) cleanupPublishedCancelledDownload(ctx context.Context, job *storageJob) {
	var status string
	queryCtx, cancel := databaseContext(ctx)
	defer cancel()
	if err := api.db.QueryRow(queryCtx, `SELECT status FROM panelio_media.storage_jobs WHERE server_id=$1 AND id=$2`, api.serverID, job.ID).Scan(&status); err == nil && status == "cancelled" && api.transferRoot != nil {
		if err = api.transferRoot.Remove(job.TargetPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("cancelled transfer publication cleanup failed")
		}
	}
}
func (api *mediaAPI) persistStorageProgress(ctx context.Context, job *storageJob, offset int64, session []byte, md5, resultID string) error {
	ctx, cancel := databaseContext(ctx)
	defer cancel()
	result, err := api.db.Exec(ctx, `UPDATE panelio_media.storage_jobs SET offset_bytes=$4,upload_session=CASE WHEN $5::bytea IS NULL THEN upload_session ELSE $5 END,
		md5_checksum=CASE WHEN $6='' THEN md5_checksum ELSE $6 END,result_file_id=CASE WHEN $7='' THEN result_file_id ELSE $7 END,lease_until=clock_timestamp()+interval '30 seconds'
		WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, offset, session, md5, resultID)
	if err == nil && result.RowsAffected() != 1 {
		return errors.New("storage job ownership lost")
	}
	return err
}
func (api *mediaAPI) runOneStorageJob(parent context.Context) error {
	if api.integrationRuntime.Load() != nil {
		if err := api.refreshIntegrationConfig(parent); err != nil {
			return err
		}
	}
	job, err := api.claimStorageJob(parent)
	if err != nil || job == nil {
		return err
	}
	if api.integrationRuntime.Load() != nil {
		if err := api.refreshIntegrationConfig(parent); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(parent, 24*time.Hour)
	runtime := api.integrationSnapshot()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				leaseCtx, stop := context.WithTimeout(ctx, 3*time.Second)
				tag, err := api.db.Exec(leaseCtx, `UPDATE panelio_media.storage_jobs SET lease_until=clock_timestamp()+interval '30 seconds' WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner)
				stop()
				if err != nil || tag.RowsAffected() != 1 {
					cancel()
					return
				}
			}
		}
	}()
	if job.Kind == "drive_download" {
		err = api.downloadDriveFile(ctx, job, runtime)
	} else if job.Kind == "organized_upload" {
		err = api.uploadOrganized(ctx, job, runtime)
	} else {
		err = api.uploadQBFile(ctx, job, runtime)
	}
	cancel()
	<-done
	if err == nil || parent.Err() != nil {
		return err
	}
	code, delay := storageErrorCode(err), time.Duration(job.Attempts*job.Attempts)*10*time.Second
	var provider *providerError
	resetUploadSession := false
	if errors.As(err, &provider) {
		code = provider.Code
		delay = max(delay, provider.RetryAfter)
		resetUploadSession = provider.Code == "google_upload_session_expired"
	}
	failCtx, stop := databaseContext(parent)
	defer stop()
	tx, failErr := api.db.Begin(failCtx)
	if failErr != nil {
		return failErr
	}
	defer tx.Rollback(failCtx)
	status := "queued"
	if job.Attempts >= 8 {
		status = "failed"
	}
	tag, failErr := tx.Exec(failCtx, `UPDATE panelio_media.storage_jobs SET status=$4,result_code=$5,available_at=clock_timestamp()+$6*interval '1 second',finished_at=CASE WHEN $4='failed' THEN clock_timestamp() ELSE NULL END,
		offset_bytes=CASE WHEN $7 THEN 0 ELSE offset_bytes END,upload_session=CASE WHEN $7 THEN NULL ELSE upload_session END,
		result_file_id=CASE WHEN $7 THEN '' ELSE result_file_id END,owner_token=NULL,lease_until=NULL
		WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='running' AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, status, code, delay.Seconds(), resetUploadSession)
	if failErr != nil {
		return failErr
	}
	if tag.RowsAffected() == 0 {
		if job.Kind == "drive_download" {
			var currentStatus string
			if statusErr := tx.QueryRow(failCtx, `SELECT status FROM panelio_media.storage_jobs WHERE server_id=$1 AND id=$2`, api.serverID, job.ID).Scan(&currentStatus); statusErr == nil && currentStatus == "cancelled" {
				api.cleanupCancelledDownload(job.ID, job.TargetPath)
			}
		}
		return nil
	}
	if status == "failed" {
		if err = api.queueTelegram(failCtx, tx, fmt.Sprintf("storage-job:%d:failed", job.ID), "Panelio 文件传输失败："+safeLogText(job.FileName, 120)+"（"+code+"）"); err != nil {
			return err
		}
	}
	return tx.Commit(failCtx)
}
func storageErrorCode(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "Google Drive") || strings.Contains(text, "Google OAuth"):
		return "google_drive_error"
	case strings.Contains(text, "qBittorrent"):
		return "qbittorrent_error"
	case strings.Contains(text, "checksum") || strings.Contains(text, "verification"):
		return "file_verification_failed"
	case strings.Contains(text, "path") || strings.Contains(text, "file"):
		return "local_file_error"
	}
	return "transfer_failed"
}

func storageSyncKey(serverID int64, job *storageJob) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%d:%s", serverID, job.ID, job.Size, job.MD5)))
	return hex.EncodeToString(sum[:])
}

func (api *mediaAPI) downloadDriveFile(ctx context.Context, job *storageJob, runtime integrationRuntime) error {
	if runtime.drive == nil || !runtime.drive.enabled() || runtime.transferRoot == nil {
		return errors.New("Google Drive is not configured")
	}
	remote, err := runtime.drive.getFile(ctx, job.GoogleFileID)
	if err != nil {
		return err
	}
	remoteModified := driveModifiedNS(remote)
	if remote.Size != job.Size || job.MD5 != "" && !strings.EqualFold(remote.MD5, job.MD5) || job.SourceModifiedNS != 0 && remoteModified != job.SourceModifiedNS {
		return errors.New("Google Drive metadata changed after queuing")
	}
	if !validTransferPath(job.TargetPath) {
		return errors.New("invalid transfer destination path")
	}
	if existing, statErr := runtime.transferRoot.Open(job.TargetPath); statErr == nil {
		defer existing.Close()
		info, statErr := existing.Stat()
		if job.MD5 != "" && statErr == nil && info.Mode().IsRegular() && info.Size() == job.Size {
			hasher := md5.New()
			_, hashErr := io.Copy(hasher, existing)
			if hashErr == nil && (job.MD5 == "" || strings.EqualFold(hex.EncodeToString(hasher.Sum(nil)), job.MD5)) {
				return api.completeStorageJob(ctx, job, "")
			}
		}
		return errors.New("transfer destination already exists")
	}
	if job.Size == 0 {
		if job.MD5 != "" && !strings.EqualFold(job.MD5, hex.EncodeToString(md5.New().Sum(nil))) {
			return errors.New("download checksum verification failed")
		}
		job.MD5 = hex.EncodeToString(md5.New().Sum(nil))
		parent := path.Dir(job.TargetPath)
		if parent != "." {
			if err = runtime.transferRoot.MkdirAll(parent, 0700); err != nil {
				return errors.New("transfer destination directory could not be created")
			}
		}
		partial := fmt.Sprintf("%s.panelio-part-%d", job.TargetPath, job.ID)
		file, openErr := runtime.transferRoot.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
		if openErr != nil {
			return errors.New("transfer destination could not be created")
		}
		if err = file.Sync(); err != nil {
			file.Close()
			return errors.New("transfer file sync failed")
		}
		if err = file.Close(); err != nil {
			return errors.New("transfer file close failed")
		}
		if err = api.persistStorageProgress(ctx, job, 0, nil, job.MD5, ""); err != nil {
			return err
		}
		return api.finishDownload(ctx, job, nil, runtime)
	}
	partial := fmt.Sprintf("%s.panelio-part-%d", job.TargetPath, job.ID)
	if !validTransferPath(partial) {
		return errors.New("invalid transfer partial path")
	}
	parent := path.Dir(job.TargetPath)
	if parent != "." {
		if err = runtime.transferRoot.MkdirAll(parent, 0700); err != nil {
			return errors.New("transfer destination directory could not be created")
		}
	}
	part, err := runtime.transferRoot.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errors.New("transfer partial file could not be opened")
	}
	defer part.Close()
	if job.Offset < 0 || job.Offset > job.Size {
		return errors.New("transfer resume offset is invalid")
	}
	if err = part.Truncate(job.Offset); err != nil {
		return errors.New("transfer partial file could not be aligned")
	}
	hasher := md5.New()
	if job.Offset > 0 {
		if _, err = part.Seek(0, io.SeekStart); err != nil {
			return errors.New("transfer partial file could not be read")
		}
		if _, err = io.CopyN(hasher, part, job.Offset); err != nil {
			return errors.New("transfer partial file is incomplete")
		}
	}
	offset := job.Offset
	for offset < job.Size {
		if err = ctx.Err(); err != nil {
			return err
		}
		length := min(transferChunkSize, job.Size-offset)
		body, rangeErr := runtime.drive.downloadRange(ctx, job.GoogleFileID, offset, offset+length-1, job.Size)
		if rangeErr != nil {
			return rangeErr
		}
		if _, err = part.Seek(offset, io.SeekStart); err != nil {
			body.Close()
			return errors.New("transfer partial file seek failed")
		}
		written, copyErr := io.CopyN(io.MultiWriter(part, hasher), body, length)
		closeErr := body.Close()
		if copyErr != nil || closeErr != nil || written != length {
			return errors.New("Google Drive returned a truncated file chunk")
		}
		if err = part.Sync(); err != nil {
			return errors.New("transfer partial file sync failed")
		}
		offset += written
		if err = api.persistStorageProgress(ctx, job, offset, nil, "", ""); err != nil {
			return err
		}
		job.Offset = offset
	}
	if _, err = part.Seek(0, io.SeekStart); err != nil {
		return errors.New("transfer checksum seek failed")
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if job.MD5 != "" && !strings.EqualFold(actual, job.MD5) {
		return errors.New("download checksum verification failed")
	}
	job.MD5 = actual
	if err = api.persistStorageProgress(ctx, job, offset, nil, job.MD5, ""); err != nil {
		return err
	}
	return api.finishDownload(ctx, job, part, runtime)
}
func (api *mediaAPI) finishDownload(ctx context.Context, job *storageJob, file *os.File, runtime integrationRuntime) error {
	if file != nil {
		if err := file.Sync(); err != nil {
			return errors.New("transfer file sync failed")
		}
		if err := file.Close(); err != nil {
			return errors.New("transfer file close failed")
		}
	}
	if _, err := runtime.transferRoot.Stat(job.TargetPath); err == nil {
		return errors.New("transfer destination already exists")
	}
	partial := fmt.Sprintf("%s.panelio-part-%d", job.TargetPath, job.ID)
	if err := runtime.transferRoot.Link(partial, job.TargetPath); err != nil {
		return errors.New("download could not be published")
	}
	if err := runtime.transferRoot.Remove(partial); err != nil {
		return errors.New("download partial file could not be removed")
	}
	if err := api.completeStorageJob(ctx, job, ""); err != nil {
		api.cleanupPublishedCancelledDownload(ctx, job)
		return err
	}
	return nil
}
func (api *mediaAPI) uploadQBFile(ctx context.Context, job *storageJob, runtime integrationRuntime) error {
	return api.uploadLocalFile(ctx, job, runtime, runtime.qbRoot)
}
func (api *mediaAPI) uploadLocalFile(ctx context.Context, job *storageJob, runtime integrationRuntime, sourceRoot *os.Root) error {
	if runtime.drive == nil || !runtime.drive.enabled() || sourceRoot == nil {
		return errors.New("local upload source or Google Drive is not configured")
	}
	if !validTransferPath(job.SourcePath) {
		return errors.New("invalid local upload file path")
	}
	if job.ResultFileID != "" {
		_, err := runtime.drive.verifyFile(ctx, job.ResultFileID, job.Size, job.MD5)
		if err != nil {
			return err
		}
		return api.completeStorageJob(ctx, job, job.ResultFileID)
	}
	file, err := sourceRoot.Open(job.SourcePath)
	if err != nil {
		return errors.New("local upload source file is unavailable")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != job.Size || info.ModTime().UnixNano() != job.SourceModifiedNS {
		return errors.New("local upload source file changed after queuing")
	}
	if job.Size <= 0 || job.Size > 1<<50 {
		return errors.New("local upload file size is unsupported")
	}
	if job.MD5 == "" {
		hasher := md5.New()
		if _, err = io.Copy(hasher, file); err != nil {
			return errors.New("local upload file could not be hashed")
		}
		job.MD5 = hex.EncodeToString(hasher.Sum(nil))
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return errors.New("local upload file could not be reset")
		}
		if err = api.persistStorageProgress(ctx, job, job.Offset, job.UploadSession, job.MD5, ""); err != nil {
			return err
		}
	}
	session := ""
	if len(job.UploadSession) > 0 {
		session, err = decryptTransferValue(runtime.transferKey, job.UploadSession)
		if err != nil {
			return &providerError{Code: "google_upload_session_expired"}
		}
	} else {
		syncKey := storageSyncKey(api.serverID, job)
		existing, lookupErr := runtime.drive.findUploadedForSyncKey(ctx, job.ParentID, syncKey)
		if lookupErr != nil {
			return lookupErr
		}
		if existing != nil {
			verified, verifyErr := runtime.drive.verifyFile(ctx, existing.ID, job.Size, job.MD5)
			if verifyErr != nil {
				return verifyErr
			}
			if err = api.persistStorageProgress(ctx, job, job.Size, nil, job.MD5, verified.ID); err != nil {
				return err
			}
			return api.completeStorageJob(ctx, job, verified.ID)
		}
		session, err = runtime.drive.startUpload(ctx, job.FileName, job.ParentID, job.Size, syncKey)
		if err != nil {
			return err
		}
		encrypted, encErr := encryptTransferValue(runtime.transferKey, session)
		if encErr != nil {
			return encErr
		}
		job.UploadSession = encrypted
		if err = api.persistStorageProgress(ctx, job, 0, encrypted, job.MD5, ""); err != nil {
			return err
		}
	}
	offset, completed, err := runtime.drive.uploadOffset(ctx, session, job.Size)
	if err != nil {
		return err
	}
	job.Offset = offset
	if completed != nil {
		verified, verifyErr := runtime.drive.verifyFile(ctx, completed.ID, job.Size, job.MD5)
		if verifyErr != nil {
			return verifyErr
		}
		if err = api.persistStorageProgress(ctx, job, job.Size, job.UploadSession, job.MD5, verified.ID); err != nil {
			return err
		}
		return api.completeStorageJob(ctx, job, verified.ID)
	}
	for offset < job.Size {
		length := min(transferChunkSize, job.Size-offset)
		chunk := make([]byte, int(length))
		n, readErr := file.ReadAt(chunk, offset)
		if readErr != nil && readErr != io.EOF || int64(n) != length {
			clear(chunk)
			return errors.New("local upload file was truncated during upload")
		}
		next, created, uploadErr := runtime.drive.uploadRange(ctx, session, chunk, offset, job.Size)
		clear(chunk)
		if uploadErr != nil {
			return uploadErr
		}
		if next <= offset || next > job.Size {
			return errors.New("Google Drive returned an invalid upload offset")
		}
		offset = next
		job.Offset = offset
		resultID := ""
		if created != nil {
			verified, verifyErr := runtime.drive.verifyFile(ctx, created.ID, job.Size, job.MD5)
			if verifyErr != nil {
				return verifyErr
			}
			job.ResultFileID = verified.ID
			resultID = verified.ID
		}
		if err = api.persistStorageProgress(ctx, job, offset, job.UploadSession, job.MD5, resultID); err != nil {
			return err
		}
	}
	if job.ResultFileID == "" {
		_, fileMeta, verifyErr := runtime.drive.uploadOffset(ctx, session, job.Size)
		if verifyErr != nil {
			return verifyErr
		}
		if fileMeta == nil {
			return errors.New("Google Drive upload did not complete")
		}
		job.ResultFileID = fileMeta.ID
	}
	verified, err := runtime.drive.verifyFile(ctx, job.ResultFileID, job.Size, job.MD5)
	if err != nil {
		return err
	}
	return api.completeStorageJob(ctx, job, verified.ID)
}
func (api *mediaAPI) completeStorageJob(ctx context.Context, job *storageJob, resultFileID string) error {
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = api.storageOwned(ctx, tx, job); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE panelio_media.storage_jobs SET status='completed',offset_bytes=size_bytes,result_file_id=$4,result_code='completed',finished_at=clock_timestamp(),owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND lease_until>clock_timestamp()`, api.serverID, job.ID, job.Owner, resultFileID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("storage job ownership lost")
	}
	text := "Panelio 文件传输完成：" + safeLogText(job.FileName, 160) + " · " + formatByteCount(job.Size)
	if err = api.queueTelegram(ctx, tx, fmt.Sprintf("storage-job:%d:completed", job.ID), text); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func formatByteCount(value int64) string {
	if value < 1024 {
		return strconv.FormatInt(value, 10) + " B"
	}
	units := []string{"KB", "MB", "GB", "TB"}
	size := float64(value)
	index := -1
	for size >= 1024 && index < len(units)-1 {
		size /= 1024
		index++
	}
	return fmt.Sprintf("%.1f %s", size, units[index])
}

func (api *mediaAPI) runOneTelegramOutbox(parent context.Context) error {
	telegram := api.integrationSnapshot().telegram
	if telegram == nil || !telegram.enabled() {
		return nil
	}
	ctx, cancel := databaseContext(parent)
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id int64
	var chat, text, owner string
	var attempts int
	err = tx.QueryRow(ctx, `SELECT id,chat_id,message_text,attempts FROM panelio_media.telegram_outbox WHERE server_id=$1 AND ((status='queued' AND available_at<=clock_timestamp()) OR (status='sending' AND lease_until<=clock_timestamp())) ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`, api.serverID).Scan(&id, &chat, &text, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempts >= 8 {
		_, err = tx.Exec(ctx, `UPDATE panelio_media.telegram_outbox SET status='failed',owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2`, api.serverID, id)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	owner = randomID()
	attempts++
	_, err = tx.Exec(ctx, `UPDATE panelio_media.telegram_outbox SET status='sending',owner_token=$3,lease_until=clock_timestamp()+interval '30 seconds',attempts=$4 WHERE server_id=$1 AND id=$2`, api.serverID, id, owner, attempts)
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	sendCtx, cancelSend := context.WithTimeout(parent, 12*time.Second)
	sendErr := telegram.sendMessage(sendCtx, chat, text)
	cancelSend()
	finishCtx, stop := databaseContext(parent)
	defer stop()
	if sendErr == nil {
		_, err = api.db.Exec(finishCtx, `UPDATE panelio_media.telegram_outbox SET status='sent',sent_at=clock_timestamp(),owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='sending'`, api.serverID, id, owner)
		return err
	}
	delay := time.Duration(attempts*attempts) * 5 * time.Second
	var provider *providerError
	if errors.As(sendErr, &provider) {
		delay = max(delay, provider.RetryAfter)
	}
	status := "queued"
	if attempts >= 8 {
		status = "failed"
	}
	_, err = api.db.Exec(finishCtx, `UPDATE panelio_media.telegram_outbox SET status=$4,available_at=clock_timestamp()+$5*interval '1 second',owner_token=NULL,lease_until=NULL WHERE server_id=$1 AND id=$2 AND owner_token=$3 AND status='sending'`, api.serverID, id, owner, status, delay.Seconds())
	return err
}
