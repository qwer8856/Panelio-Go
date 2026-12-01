package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type qbClient struct {
	base, user, password string
	http                 *http.Client
	mu                   sync.Mutex
	cookie               string
}

func newQBClient(c integrationConfig) *qbClient {
	if c.qbURL == "" {
		return nil
	}
	return &qbClient{base: strings.TrimRight(c.qbURL, "/"), user: c.qbUsername, password: c.qbPassword, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (q *qbClient) enabled() bool { return q != nil && q.base != "" }
func (q *qbClient) request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cookie == "" {
		form := url.Values{"username": {q.user}, "password": {q.password}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.base+"/api/v2/auth/login", strings.NewReader(form.Encode()))
		if err != nil {
			return nil, errors.New("qBittorrent request failed")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := q.http.Do(req)
		if err != nil {
			return nil, errors.New("qBittorrent is unavailable")
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 1025))
		resp.Body.Close()
		if readErr != nil || len(data) > 1024 || resp.StatusCode != 200 || strings.TrimSpace(string(data)) != "Ok." {
			return nil, errors.New("qBittorrent login failed")
		}
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "SID" && cookie.Value != "" {
				q.cookie = cookie.Name + "=" + cookie.Value
				break
			}
		}
		if q.cookie == "" {
			return nil, errors.New("qBittorrent did not return a session cookie")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, q.base+path, body)
	if err != nil {
		return nil, errors.New("qBittorrent request failed")
	}
	req.Header.Set("Cookie", q.cookie)
	baseURL, _ := url.Parse(q.base)
	req.Header.Set("Origin", baseURL.Scheme+"://"+baseURL.Host)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, errors.New("qBittorrent is unavailable")
	}
	if resp.StatusCode == 403 {
		resp.Body.Close()
		q.cookie = ""
		return nil, errors.New("qBittorrent session expired")
	}
	return resp, nil
}

type qbTorrent struct {
	Hash        string `json:"hash"`
	Name        string `json:"name"`
	State       string `json:"state"`
	ContentPath string `json:"content_path"`
	Size        int64  `json:"size"`
	AmountLeft  int64  `json:"amount_left"`
}

func (q *qbClient) completed(ctx context.Context) ([]qbTorrent, error) {
	if !q.enabled() {
		return nil, nil
	}
	resp, err := q.request(ctx, http.MethodGet, "/api/v2/torrents/info?filter=completed", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("qBittorrent torrent list failed")
	}
	var torrents []qbTorrent
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&torrents) != nil {
		return nil, errors.New("qBittorrent returned invalid torrent data")
	}
	completed := make([]qbTorrent, 0)
	for _, torrent := range torrents {
		if len(torrent.Hash) != 40 || !isHex(torrent.Hash) || torrent.Name == "" || len(torrent.Name) > 1024 || torrent.ContentPath == "" || torrent.Size < 0 || torrent.AmountLeft != 0 {
			continue
		}
		state := strings.ToLower(torrent.State)
		completedState := state == "uploading" || state == "stalledup" || state == "queuedup" || state == "forcedup" || state == "pausedup" || state == "checkingup" || state == "moving" || state == "completed"
		if !completedState {
			continue
		}
		completed = append(completed, torrent)
	}
	return completed, nil
}
func isHex(value string) bool {
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}
func qbTorrentPath(root string, torrent qbTorrent) (string, error) {
	path := filepath.Clean(torrent.ContentPath)
	if !filepath.IsAbs(path) {
		return "", errors.New("qBittorrent returned a relative content path")
	}
	rel, err := filepath.Rel(filepath.Clean(root), path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("qBittorrent file is outside the configured completed directory")
	}
	return filepath.ToSlash(rel), nil
}
