package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type integrationConfig struct {
	tmdbFromDefault                                                    bool
	driveClientID, driveClientSecret, driveRefreshToken, driveFolderID string
	transferRoot, qbRoot                                               string
	transferKey                                                        []byte
	qbURL, qbUsername, qbPassword                                      string
	telegramToken, telegramWebhookSecret                               string
	telegramChats                                                      []string
	tmdbToken                                                          string
	tmdbURL, tvdbKey, tvdbPIN, tvdbURL, doubanToken, doubanURL         string
}

var (
	googleFileIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	telegramTokenPattern  = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{20,100}$`)
	telegramSecretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,256}$`)
	md5Pattern            = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)
)

func loadIntegrationConfig() (integrationConfig, error) {
	c, err := loadIntegrationConfigFromEnv()
	if err != nil {
		return c, err
	}
	return c, validateIntegrationConfig(c)
}

func loadIntegrationConfigFromEnv() (integrationConfig, error) {
	get := func(key string) string { return strings.TrimSpace(os.Getenv(key)) }
	c := integrationConfig{
		tmdbFromDefault: true,
		driveClientID:   get("PANELIO_MEDIA_DRIVE_CLIENT_ID"), driveClientSecret: get("PANELIO_MEDIA_DRIVE_CLIENT_SECRET"),
		driveRefreshToken: get("PANELIO_MEDIA_DRIVE_REFRESH_TOKEN"), driveFolderID: get("PANELIO_MEDIA_DRIVE_FOLDER_ID"),
		transferRoot: get("PANELIO_MEDIA_TRANSFER_ROOT"), qbRoot: get("PANELIO_MEDIA_QB_COMPLETED_ROOT"),
		qbURL: get("PANELIO_MEDIA_QB_URL"), qbUsername: get("PANELIO_MEDIA_QB_USERNAME"), qbPassword: os.Getenv("PANELIO_MEDIA_QB_PASSWORD"),
		telegramToken: get("PANELIO_MEDIA_TG_BOT_TOKEN"), telegramWebhookSecret: get("PANELIO_MEDIA_TG_WEBHOOK_SECRET"),
		tmdbURL: get("PANELIO_MEDIA_TMDB_API_URL"),
	}
	if keyText := get("PANELIO_MEDIA_TRANSFER_KEY"); keyText != "" {
		key, err := base64.RawURLEncoding.DecodeString(keyText)
		if err != nil || len(key) != 32 {
			return c, errors.New("transfer key must be a base64url 32-byte key")
		}
		c.transferKey = key
	}
	chats := get("PANELIO_MEDIA_TG_CHAT_IDS")
	if chats != "" {
		seen := map[string]bool{}
		for _, part := range strings.Split(chats, ",") {
			id := strings.TrimSpace(part)
			number, err := strconv.ParseInt(id, 10, 64)
			if err != nil || number == 0 || seen[id] {
				return c, errors.New("Telegram chat IDs must be unique non-zero integers")
			}
			seen[id] = true
			c.telegramChats = append(c.telegramChats, id)
		}
	}
	return c, nil
}

func validateIntegrationConfig(c integrationConfig) error {
	for _, value := range []string{c.driveClientID, c.driveClientSecret, c.driveRefreshToken, c.qbURL, c.qbUsername, c.qbPassword} {
		if len(value) > 2048 || strings.ContainsFunc(value, unicode.IsControl) {
			return errors.New("integration credential contains invalid characters or is too long")
		}
	}
	driveCount := 0
	for _, v := range []string{c.driveClientID, c.driveClientSecret, c.driveRefreshToken} {
		if v != "" {
			driveCount++
		}
	}
	if driveCount != 0 && driveCount != 3 {
		return errors.New("Google Drive OAuth configuration must include client ID, client secret and refresh token")
	}
	if driveCount == 3 {
		if c.driveFolderID != "" && !googleFileIDPattern.MatchString(c.driveFolderID) {
			return errors.New("invalid Google Drive destination folder ID")
		}
		if len(c.transferKey) != 32 {
			return errors.New("configured Drive access requires a base64url 32-byte transfer key")
		}
		if c.transferRoot == "" {
			return errors.New("configured Drive transfers require PANELIO_MEDIA_TRANSFER_ROOT")
		}
	}
	if c.transferRoot != "" && !filepath.IsAbs(c.transferRoot) {
		return errors.New("transfer root must be an absolute path")
	}
	qbCount := 0
	for _, v := range []string{c.qbURL, c.qbUsername, c.qbPassword} {
		if v != "" {
			qbCount++
		}
	}
	if qbCount != 0 && qbCount != 3 {
		return errors.New("qBittorrent requires URL, username, password and completed download root")
	}
	if qbCount == 3 && (driveCount != 3 || c.qbRoot == "") {
		return errors.New("qBittorrent transfer requires Google Drive OAuth configuration and a completed download root")
	}
	if c.qbRoot != "" && !filepath.IsAbs(c.qbRoot) {
		return errors.New("qBittorrent completed root must be an absolute path")
	}
	if qbCount == 3 {
		parsed, err := url.Parse(c.qbURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" || strings.ContainsAny(c.qbURL, "\r\n") {
			return errors.New("invalid qBittorrent base URL")
		}
	}
	if c.telegramToken != "" {
		if !telegramTokenPattern.MatchString(c.telegramToken) || !telegramSecretPattern.MatchString(c.telegramWebhookSecret) || len(c.telegramChats) == 0 {
			return errors.New("Telegram requires a valid bot token, webhook secret of at least 16 characters and an allowed chat ID")
		}
	} else if c.telegramWebhookSecret != "" || len(c.telegramChats) > 0 {
		return errors.New("Telegram webhook secret and chat IDs require a bot token")
	}
	seenChats := map[string]bool{}
	if len(c.telegramChats) > 50 {
		return errors.New("too many Telegram destinations")
	}
	for _, id := range c.telegramChats {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n == 0 || strconv.FormatInt(n, 10) != id || seenChats[id] {
			return errors.New("invalid Telegram destination")
		}
		seenChats[id] = true
	}
	if len(c.tmdbToken) > 2048 || strings.ContainsFunc(c.tmdbToken, unicode.IsControl) {
		return errors.New("invalid TMDB token")
	}
	for _, endpoint := range []string{c.tmdbURL, c.tvdbURL, c.doubanURL} {
		if _, err := metadataAPIURL(endpoint); err != nil {
			return err
		}
	}
	for _, secret := range []string{c.tvdbKey, c.tvdbPIN, c.doubanToken} {
		if len(secret) > 2048 || strings.ContainsFunc(secret, unicode.IsControl) {
			return errors.New("invalid metadata credential")
		}
	}
	return nil
}

func encryptTransferValue(key []byte, value string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("transfer encryption is unavailable")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("transfer encryption is unavailable")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, errors.New("transfer encryption is unavailable")
	}
	return append(nonce, aead.Seal(nil, nonce, []byte(value), []byte("panelio-storage-session-v1"))...), nil
}
func decryptTransferValue(key, encrypted []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", errors.New("transfer encryption is unavailable")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", errors.New("transfer encryption is unavailable")
	}
	if len(encrypted) < aead.NonceSize() {
		return "", errors.New("transfer session is invalid")
	}
	nonce := encrypted[:aead.NonceSize()]
	plain, err := aead.Open(nil, nonce, encrypted[aead.NonceSize():], []byte("panelio-storage-session-v1"))
	if err != nil {
		return "", errors.New("transfer session is invalid")
	}
	return string(plain), nil
}

type driveClient struct {
	clientID, clientSecret, refreshToken, folderID string
	http                                           *http.Client
	apiBase, uploadBase, oauthURL                  string
	mu                                             sync.Mutex
	accessToken                                    string
	tokenExpiry                                    time.Time
}

func newDriveClient(c integrationConfig) *driveClient {
	return &driveClient{clientID: c.driveClientID, clientSecret: c.driveClientSecret, refreshToken: c.driveRefreshToken, folderID: c.driveFolderID,
		http:    &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		apiBase: "https://www.googleapis.com/drive/v3", uploadBase: "https://www.googleapis.com/upload/drive/v3", oauthURL: "https://oauth2.googleapis.com/token"}
}
func (d *driveClient) enabled() bool { return d != nil && d.clientID != "" }
func (d *driveClient) token(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Until(d.tokenExpiry) > time.Minute {
		return d.accessToken, nil
	}
	form := url.Values{"client_id": {d.clientID}, "client_secret": {d.clientSecret}, "refresh_token": {d.refreshToken}, "grant_type": {"refresh_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.oauthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", errors.New("Google OAuth request failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.http.Do(req)
	if err != nil {
		return "", errors.New("Google OAuth service is unavailable")
	}
	defer resp.Body.Close()
	var result struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result)
	if resp.StatusCode != http.StatusOK {
		switch result.Error {
		case "invalid_grant":
			return "", &providerError{Code: "google_oauth_token_rejected"}
		case "invalid_client", "unauthorized_client":
			return "", &providerError{Code: "google_oauth_client_rejected"}
		default:
			if resp.StatusCode == http.StatusTooManyRequests {
				return "", &providerError{Code: "google_oauth_quota_limited"}
			}
			if resp.StatusCode >= 500 {
				return "", errors.New("Google OAuth service is unavailable")
			}
			return "", &providerError{Code: "google_oauth_authorization_rejected"}
		}
	}
	if decodeErr != nil || result.AccessToken == "" || result.TokenType != "Bearer" || result.ExpiresIn < 60 {
		return "", errors.New("Google OAuth returned an invalid token response")
	}
	d.accessToken = result.AccessToken
	d.tokenExpiry = time.Now().Add(time.Duration(result.ExpiresIn) * time.Second)
	return d.accessToken, nil
}
