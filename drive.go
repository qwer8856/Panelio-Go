package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type driveFile struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	MimeType  string   `json:"mimeType"`
	Size      int64    `json:"size_bytes"`
	SizeText  string   `json:"size"`
	MD5       string   `json:"md5Checksum"`
	Modified  string   `json:"modifiedTime"`
	Parents   []string `json:"parents"`
	DriveID   string   `json:"driveId,omitempty"`
	OwnedByMe *bool    `json:"ownedByMe,omitempty"`
}

func driveModifiedNS(file driveFile) int64 {
	if file.Modified == "" {
		return 0
	}
	modified, err := time.Parse(time.RFC3339Nano, file.Modified)
	if err != nil || modified.IsZero() {
		return 0
	}
	return modified.UnixNano()
}

func (d *driveClient) authorized(ctx context.Context, method, target string, body io.Reader) (*http.Response, error) {
	token, err := d.token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, errors.New("Google Drive request failed")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, errors.New("Google Drive service is unavailable")
	}
	if resp.StatusCode == 401 {
		resp.Body.Close()
		d.mu.Lock()
		d.tokenExpiry = time.Time{}
		d.mu.Unlock()
		return nil, errors.New("Google Drive authorization expired; refresh token was rejected")
	}
	return resp, nil
}
func (d *driveClient) listFiles(ctx context.Context, query, pageToken string) ([]driveFile, string, error) {
	root, err := d.folderInfo(ctx, d.folderID)
	if err != nil {
		return nil, "", err
	}
	return d.listFilesInSpace(ctx, root.ID, root.DriveID, query, pageToken)
}

func (d *driveClient) listFilesInFolder(ctx context.Context, folderID, query, pageToken string) ([]driveFile, string, error) {
	return d.listFilesInSpace(ctx, folderID, "", query, pageToken)
}
func (d *driveClient) listFilesInSpace(ctx context.Context, folderID, driveID, query, pageToken string) ([]driveFile, string, error) {
	if !d.enabled() {
		return nil, "", errors.New("Google Drive is not configured")
	}
	params := url.Values{"pageSize": {"100"}, "orderBy": {"name"}, "fields": {"nextPageToken,incompleteSearch,files(id,name,mimeType,size,md5Checksum,modifiedTime,parents,driveId,ownedByMe)"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "q": {"trashed = false"}}
	if driveID != "" {
		if !googleFileIDPattern.MatchString(driveID) {
			return nil, "", errors.New("invalid shared drive ID")
		}
		params.Set("corpora", "drive")
		params.Set("driveId", driveID)
	}
	if folderID != "" {
		if !googleFileIDPattern.MatchString(folderID) {
			return nil, "", errors.New("invalid Google Drive folder ID")
		}
		params.Set("q", params.Get("q")+" and '"+folderID+"' in parents")
	}
	if query != "" {
		escaped := strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(query)
		params.Set("q", params.Get("q")+" and name contains '"+escaped+"'")
	}
	if pageToken != "" {
		if len(pageToken) > 2048 || strings.ContainsAny(pageToken, "\r\n") {
			return nil, "", errors.New("invalid Google Drive page token")
		}
		params.Set("pageToken", pageToken)
	}
	resp, err := d.authorized(ctx, http.MethodGet, d.apiBase+"/files?"+params.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", googleStatusError(resp.StatusCode)
	}
	var result struct {
		Files      []driveFile `json:"files"`
		Next       string      `json:"nextPageToken"`
		Incomplete bool        `json:"incompleteSearch"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result) != nil {
		return nil, "", errors.New("Google Drive returned invalid metadata")
	}
	if result.Incomplete {
		return nil, "", errors.New("Google Drive search was incomplete; scan was not applied")
	}
	for i := range result.Files {
		if !googleFileIDPattern.MatchString(result.Files[i].ID) || result.Files[i].Name == "" || len(result.Files[i].Name) > 1024 {
			return nil, "", errors.New("Google Drive returned invalid file metadata")
		}
		if result.Files[i].SizeText != "" {
			size, e := strconv.ParseInt(result.Files[i].SizeText, 10, 64)
			if e != nil || size < 0 {
				return nil, "", errors.New("Google Drive returned invalid file size")
			}
			result.Files[i].Size = size
		}
	}
	return result.Files, result.Next, nil
}
func googleStatusError(status int) error {
	switch status {
	case 401, 403:
		return errors.New("Google Drive authorization or permission was rejected")
	case 404:
		return errors.New("Google Drive file or folder was not found")
	case 429:
		return errors.New("Google Drive quota limit reached; retry later")
	case 500, 502, 503, 504:
		return errors.New("Google Drive is temporarily unavailable")
	}
	return errors.New("Google Drive request failed")
}
func (d *driveClient) getFile(ctx context.Context, id string) (driveFile, error) {
	file, err := d.getMetadata(ctx, id)
	if err == nil && strings.HasPrefix(file.MimeType, "application/vnd.google-apps.") {
		return file, errors.New("Google Docs editor files must be exported before download")
	}
	return file, err
}
func (d *driveClient) getMetadata(ctx context.Context, id string) (driveFile, error) {
	var file driveFile
	if !googleFileIDPattern.MatchString(id) {
		return file, errors.New("invalid Google Drive file ID")
	}
	params := url.Values{"fields": {"id,name,mimeType,size,md5Checksum,modifiedTime,parents,driveId,ownedByMe"}, "supportsAllDrives": {"true"}}
	resp, err := d.authorized(ctx, http.MethodGet, d.apiBase+"/files/"+url.PathEscape(id)+"?"+params.Encode(), nil)
	if err != nil {
		return file, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return file, googleStatusError(resp.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&file) != nil || !googleFileIDPattern.MatchString(file.ID) || (id != "root" && file.ID != id) || file.Name == "" {
		return file, errors.New("Google Drive returned invalid file metadata")
	}
	if file.SizeText != "" {
		file.Size, err = strconv.ParseInt(file.SizeText, 10, 64)
		if err != nil || file.Size < 0 {
			return file, errors.New("Google Drive returned invalid file size")
		}
	}
	return file, nil
}

func (d *driveClient) folderInfo(ctx context.Context, id string) (driveFile, error) {
	if id == "" {
		id = "root"
	}
	file, err := d.getMetadata(ctx, id)
	if err != nil {
		return file, err
	}
	if file.MimeType != "application/vnd.google-apps.folder" {
		return file, errors.New("Google Drive source must be a folder")
	}
	return file, nil
}
func driveSpaceKind(file driveFile) string {
	if file.DriveID != "" {
		return "shared_drive"
	}
	if file.OwnedByMe == nil {
		return "unknown"
	}
	if *file.OwnedByMe {
		return "my_drive"
	}
	return "shared_with_me"
}

func (api *mediaAPI) driveSpaces(w http.ResponseWriter, r *http.Request, user mediaUser) {
	d := api.integrationSnapshot().drive
	if !d.enabled() {
		writeError(w, 409, "google_drive_not_configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	root, err := d.folderInfo(ctx, d.folderID)
	if err != nil {
		integrationError(w, err)
		return
	}
	token := r.URL.Query().Get("page_token")
	if len(token) > 2048 || strings.ContainsAny(token, "\r\n") {
		writeError(w, 400, "invalid_drive_query")
		return
	}
	params := url.Values{"pageSize": {"100"}, "fields": {"nextPageToken,drives(id,name)"}}
	if token != "" {
		params.Set("pageToken", token)
	}
	resp, err := d.authorized(ctx, "GET", d.apiBase+"/drives?"+params.Encode(), nil)
	if err != nil {
		integrationError(w, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		integrationError(w, googleStatusError(resp.StatusCode))
		return
	}
	var result struct {
		Drives []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"drives"`
		Next string `json:"nextPageToken"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result) != nil {
		writeError(w, 502, "google_drive_invalid_response")
		return
	}
	writeJSON(w, 200, map[string]any{"folder_id": root.ID, "folder_name": root.Name, "space_kind": driveSpaceKind(root), "drive_id": root.DriveID, "shared_drives": result.Drives, "next_page_token": result.Next})
}
func (d *driveClient) downloadRange(ctx context.Context, id string, start, end, total int64) (io.ReadCloser, error) {
	params := url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	target := d.apiBase + "/files/" + url.PathEscape(id) + "?" + params.Encode()
	token, err := d.token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("Google Drive download failed")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, errors.New("Google Drive download connection failed")
	}
	if resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 404 || resp.StatusCode == 429 {
			return nil, googleStatusError(resp.StatusCode)
		}
		return nil, errors.New("Google Drive did not honor the byte range")
	}
	if resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end, total) {
		resp.Body.Close()
		return nil, errors.New("Google Drive returned an unexpected byte range")
	}
	return resp.Body, nil
}
func (d *driveClient) startUpload(ctx context.Context, name, parent string, size int64, syncKey string) (string, error) {
	if !d.enabled() {
		return "", errors.New("Google Drive is not configured")
	}
	metadata := map[string]any{"name": name}
	if parent != "" {
		metadata["parents"] = []string{parent}
	}
	if len(syncKey) != 64 || !isHex(syncKey) {
		return "", errors.New("Google Drive sync key is invalid")
	}
	metadata["appProperties"] = map[string]string{"panelio_sync_key": syncKey}
	body, _ := json.Marshal(metadata)
	params := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}, "fields": {"id,name,size,md5Checksum"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.uploadBase+"/files?"+params.Encode(), bytes.NewReader(body))
	if err != nil {
		return "", errors.New("Google Drive upload setup failed")
	}
	token, err := d.token(ctx)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := d.http.Do(req)
	if err != nil {
		return "", errors.New("Google Drive upload setup connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return "", googleStatusError(resp.StatusCode)
	}
	location := resp.Header.Get("Location")
	parsed, err := url.Parse(location)
	if err != nil || !d.validUploadSession(parsed) || parsed.Fragment != "" || len(parsed.Query()) == 0 {
		return "", errors.New("Google Drive returned an invalid upload session")
	}
	return parsed.String(), nil
}

func (d *driveClient) findUploadedForSyncKey(ctx context.Context, parent, syncKey string) (*driveFile, error) {
	if len(syncKey) != 64 || !isHex(syncKey) {
		return nil, errors.New("Google Drive sync key is invalid")
	}
	clauses := []string{"trashed = false", "appProperties has { key='panelio_sync_key' and value='" + syncKey + "'}"}
	if parent != "" {
		if !googleFileIDPattern.MatchString(parent) {
			return nil, errors.New("invalid Google Drive destination folder ID")
		}
		clauses = append(clauses, "'"+parent+"' in parents")
	}
	params := url.Values{
		"pageSize":                  {"2"},
		"fields":                    {"files(id,name,mimeType,size,md5Checksum,modifiedTime,parents)"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
		"q":                         {strings.Join(clauses, " and ")},
	}
	resp, err := d.authorized(ctx, http.MethodGet, d.apiBase+"/files?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, googleStatusError(resp.StatusCode)
	}
	var result struct {
		Files []driveFile `json:"files"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result) != nil || len(result.Files) > 1 {
		return nil, errors.New("Google Drive returned invalid sync results")
	}
	if len(result.Files) == 0 {
		return nil, nil
	}
	file := result.Files[0]
	if !googleFileIDPattern.MatchString(file.ID) || file.Name == "" || file.SizeText == "" {
		return nil, errors.New("Google Drive returned invalid sync metadata")
	}
	file.Size, err = strconv.ParseInt(file.SizeText, 10, 64)
	if err != nil || file.Size < 0 {
		return nil, errors.New("Google Drive returned invalid sync file size")
	}
	return &file, nil
}

func driveUploadSessionError(status int) error {
	if status == http.StatusNotFound || status == http.StatusGone {
		return &providerError{Code: "google_upload_session_expired"}
	}
	return googleStatusError(status)
}

func (d *driveClient) uploadRange(ctx context.Context, session string, chunk []byte, start, total int64) (int64, *driveFile, error) {
	parsed, err := url.Parse(session)
	if err != nil || !d.validUploadSession(parsed) {
		return 0, nil, errors.New("Google Drive upload session is invalid")
	}
	end := start + int64(len(chunk)) - 1
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, parsed.String(), bytes.NewReader(chunk))
	if err != nil {
		return 0, nil, errors.New("Google Drive upload failed")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", strconv.Itoa(len(chunk)))
	req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	resp, err := d.http.Do(req)
	if err != nil {
		return 0, nil, errors.New("Google Drive upload connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 308 {
		last := int64(-1)
		if text := strings.TrimSpace(resp.Header.Get("Range")); text != "" {
			if _, scanErr := fmt.Sscanf(text, "bytes=0-%d", &last); scanErr != nil || last < 0 {
				return 0, nil, errors.New("Google Drive returned an invalid upload offset")
			}
		}
		return last + 1, nil, nil
	}
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		return 0, nil, driveUploadSessionError(resp.StatusCode)
	}
	var file driveFile
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&file) != nil || !googleFileIDPattern.MatchString(file.ID) {
		return 0, nil, errors.New("Google Drive returned invalid upload metadata")
	}
	return total, &file, nil
}
func (d *driveClient) uploadOffset(ctx context.Context, session string, total int64) (int64, *driveFile, error) {
	parsed, err := url.Parse(session)
	if err != nil || !d.validUploadSession(parsed) {
		return 0, nil, errors.New("Google Drive upload session is invalid")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, parsed.String(), nil)
	if err != nil {
		return 0, nil, errors.New("Google Drive upload status request failed")
	}
	req.Header.Set("Content-Length", "0")
	req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
	resp, err := d.http.Do(req)
	if err != nil {
		return 0, nil, errors.New("Google Drive upload status check failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 || resp.StatusCode == 201 {
		var file driveFile
		if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&file) != nil || !googleFileIDPattern.MatchString(file.ID) {
			return 0, nil, errors.New("Google Drive returned invalid upload metadata")
		}
		return total, &file, nil
	}
	if resp.StatusCode != 308 {
		return 0, nil, driveUploadSessionError(resp.StatusCode)
	}
	last := int64(-1)
	if text := strings.TrimSpace(resp.Header.Get("Range")); text != "" {
		if _, err := fmt.Sscanf(text, "bytes=0-%d", &last); err != nil || last < 0 || last >= total {
			return 0, nil, errors.New("Google Drive returned an invalid upload offset")
		}
	}
	return last + 1, nil, nil
}
func (d *driveClient) verifyFile(ctx context.Context, id string, size int64, md5 string) (driveFile, error) {
	file, err := d.getFile(ctx, id)
	if err != nil {
		return file, err
	}
	if file.Size != size || md5 != "" && !strings.EqualFold(file.MD5, md5) {
		return file, errors.New("Google Drive file verification failed")
	}
	return file, nil
}
func (d *driveClient) validUploadSession(parsed *url.URL) bool {
	base, err := url.Parse(d.uploadBase)
	return err == nil && base.Scheme == "https" && parsed.Scheme == "https" && parsed.Host == base.Host && parsed.User == nil && parsed.Path == "/upload/drive/v3/files"
}
