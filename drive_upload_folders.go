package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func (d *driveClient) ensureFolder(ctx context.Context, parent, name string) (string, error) {
	folder, err := d.folderInfo(ctx, parent)
	if err != nil {
		return "", err
	}
	escape := strings.NewReplacer("\\", "\\\\", "'", "\\'")
	params := url.Values{"q": {"trashed=false and mimeType='application/vnd.google-apps.folder' and '" + parent + "' in parents and name='" + escape.Replace(name) + "'"}, "fields": {"files(id,name),incompleteSearch"}, "pageSize": {"2"}, "supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}}
	if folder.DriveID != "" {
		params.Set("driveId", folder.DriveID)
		params.Set("corpora", "drive")
	}
	response, err := d.authorized(ctx, "GET", d.apiBase+"/files?"+params.Encode(), nil)
	if err != nil {
		return "", err
	}
	var result struct {
		Files      []driveFile `json:"files"`
		Incomplete bool        `json:"incompleteSearch"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result)
	response.Body.Close()
	if response.StatusCode != 200 {
		return "", googleStatusError(response.StatusCode)
	}
	if err != nil || result.Incomplete || len(result.Files) > 1 {
		return "", errors.New("Google Drive directory lookup is ambiguous or invalid")
	}
	if len(result.Files) == 1 {
		if !googleFileIDPattern.MatchString(result.Files[0].ID) {
			return "", errors.New("Google Drive returned invalid folder ID")
		}
		return result.Files[0].ID, nil
	}
	data, _ := json.Marshal(map[string]any{"name": name, "mimeType": "application/vnd.google-apps.folder", "parents": []string{parent}})
	token, err := d.token(ctx)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", d.apiBase+"/files?supportsAllDrives=true&fields=id", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	response, err = d.http.Do(req)
	if err != nil {
		return "", errors.New("Google Drive directory creation connection failed")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 && response.StatusCode != 201 {
		return "", googleStatusError(response.StatusCode)
	}
	var created driveFile
	if json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&created) != nil || !googleFileIDPattern.MatchString(created.ID) {
		return "", errors.New("Google Drive returned invalid directory metadata")
	}
	return created.ID, nil
}
