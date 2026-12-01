package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type telegramClient struct {
	token, webhookSecret string
	chats                map[string]bool
	http                 *http.Client
	baseURL              string
}

func newTelegramClient(c integrationConfig) *telegramClient {
	chats := make(map[string]bool, len(c.telegramChats))
	for _, id := range c.telegramChats {
		chats[id] = true
	}
	if c.telegramToken == "" {
		return nil
	}
	return &telegramClient{token: c.telegramToken, webhookSecret: c.telegramWebhookSecret, chats: chats, http: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, baseURL: "https://api.telegram.org"}
}
func (t *telegramClient) enabled() bool { return t != nil && t.token != "" }
func (t *telegramClient) check(ctx context.Context) (string, error) {
	var bot struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		IsBot    bool   `json:"is_bot"`
	}
	if err := t.call(ctx, "getMe", nil, &bot); err != nil {
		return "", err
	}
	if bot.ID <= 0 || !bot.IsBot {
		return "", errors.New("Telegram bot identity check failed")
	}
	for chatID := range t.chats {
		var chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		}
		if err := t.call(ctx, "getChat", url.Values{"chat_id": {chatID}}, &chat); err != nil {
			return "", err
		}
		expected, _ := strconv.ParseInt(chatID, 10, 64)
		if chat.ID != expected || (chat.Type != "private" && chat.Type != "group" && chat.Type != "supergroup" && chat.Type != "channel") {
			return "", errors.New("Telegram allowed chat validation failed")
		}
	}
	return safeLogText(bot.Username, 64), nil
}
func (t *telegramClient) call(ctx context.Context, method string, query url.Values, out any) error {
	target := t.baseURL + "/bot" + t.token + "/" + method
	if query != nil {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return errors.New("Telegram request failed")
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return errors.New("Telegram service is unavailable")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil || len(data) >= 16<<10 {
		return errors.New("Telegram returned an invalid response")
	}
	var result struct {
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
		ErrorCode  int             `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.Unmarshal(data, &result) != nil {
		return errors.New("Telegram returned an invalid response")
	}
	if resp.StatusCode == 429 || result.ErrorCode == 429 {
		return &providerError{Code: "telegram_rate_limited", RetryAfter: time.Duration(max(1, result.Parameters.RetryAfter)) * time.Second}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		return errors.New("Telegram API check failed")
	}
	if err = json.Unmarshal(result.Result, out); err != nil {
		return errors.New("Telegram returned an invalid response")
	}
	return nil
}
func (t *telegramClient) sendMessage(ctx context.Context, chatID, text string) error {
	if !t.enabled() || !t.chats[chatID] {
		return errors.New("Telegram destination is not allowed")
	}
	if len(text) > 4000 {
		return errors.New("Telegram message exceeds the configured limit")
	}
	body, err := json.Marshal(map[string]string{"chat_id": chatID, "text": text})
	if err != nil {
		return errors.New("Telegram message could not be encoded")
	}
	endpoint := t.baseURL + "/bot" + t.token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return errors.New("Telegram request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return errors.New("Telegram service is unavailable")
	}
	defer resp.Body.Close()
	var result struct {
		OK         bool `json:"ok"`
		ErrorCode  int  `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result) != nil {
		return errors.New("Telegram returned an invalid response")
	}
	if resp.StatusCode == 429 || result.ErrorCode == 429 {
		return &providerError{Code: "telegram_rate_limited", RetryAfter: time.Duration(max(1, result.Parameters.RetryAfter)) * time.Second}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		return errors.New("Telegram message delivery failed")
	}
	return nil
}

func (t *telegramClient) setWebhook(ctx context.Context, webhookURL string) error {
	parsed, err := url.ParseRequestURI(webhookURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !t.enabled() || !telegramSecretPattern.MatchString(t.webhookSecret) {
		return errors.New("Telegram webhook configuration is invalid")
	}
	body, err := json.Marshal(map[string]any{
		"url":                  webhookURL,
		"secret_token":         t.webhookSecret,
		"allowed_updates":      []string{"message"},
		"drop_pending_updates": false,
	})
	if err != nil {
		return errors.New("Telegram webhook request could not be encoded")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/bot"+t.token+"/setWebhook", strings.NewReader(string(body)))
	if err != nil {
		return errors.New("Telegram webhook request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.http.Do(req)
	if err != nil {
		return errors.New("Telegram service is unavailable")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil || len(data) >= 16<<10 {
		return errors.New("Telegram returned an invalid response")
	}
	var result struct {
		OK         bool `json:"ok"`
		Result     bool `json:"result"`
		ErrorCode  int  `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if json.Unmarshal(data, &result) != nil {
		return errors.New("Telegram returned an invalid response")
	}
	if resp.StatusCode == 429 || result.ErrorCode == 429 {
		return &providerError{Code: "telegram_rate_limited", RetryAfter: time.Duration(max(1, result.Parameters.RetryAfter)) * time.Second}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK || !result.Result {
		return errors.New("Telegram rejected webhook registration")
	}
	return nil
}

type telegramUpdate struct {
	ID      int64 `json:"update_id"`
	Message *struct {
		Text string `json:"text"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"message"`
}

type telegramWebhookInfo struct {
	URL           string `json:"url"`
	Pending       int    `json:"pending_update_count"`
	LastErrorDate int64  `json:"last_error_date"`
}

func (t *telegramClient) webhookInfo(ctx context.Context) (telegramWebhookInfo, error) {
	var info telegramWebhookInfo
	if err := t.call(ctx, "getWebhookInfo", nil, &info); err != nil {
		return info, err
	}
	if info.Pending < 0 || info.LastErrorDate < 0 {
		return info, errors.New("Telegram returned invalid webhook status")
	}
	if info.URL != "" {
		parsed, err := url.ParseRequestURI(info.URL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return info, errors.New("Telegram returned invalid webhook status")
		}
	}
	return info, nil
}

func (api *mediaAPI) telegramWebhook(w http.ResponseWriter, r *http.Request) {
	if api.integrationRuntime.Load() != nil {
		if err := api.refreshIntegrationConfig(r.Context()); err != nil {
			writeError(w, 503, "storage_config_load_failed")
			return
		}
	}
	telegram := api.integrationSnapshot().telegram
	if telegram == nil || !telegram.enabled() {
		http.NotFound(w, r)
		return
	}
	provided := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if len(provided) != len(telegram.webhookSecret) || subtle.ConstantTimeCompare([]byte(provided), []byte(telegram.webhookSecret)) != 1 {
		writeError(w, 401, "telegram_webhook_unauthorized")
		return
	}
	publicURL, err := url.Parse(api.publicAddress(r.Context()))
	if err != nil || publicURL.Host == "" {
		writeError(w, 503, "telegram_public_url_required")
		return
	}
	if !strings.EqualFold(r.Host, publicURL.Host) {
		api.recordSystemLog(r.Context(), "warning", "telegram", "webhook_host_rejected")
		writeError(w, 421, "telegram_webhook_host_mismatch")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var update telegramUpdate
	decoder := json.NewDecoder(r.Body)
	if decoder.Decode(&update) != nil || update.ID < 0 {
		writeError(w, 400, "invalid_telegram_update")
		return
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, 400, "invalid_telegram_update")
		return
	}
	if update.Message == nil || update.Message.Chat.ID == 0 || len(update.Message.Text) > 512 {
		w.WriteHeader(http.StatusOK)
		return
	}
	chatID := strconv.FormatInt(update.Message.Chat.ID, 10)
	if !telegram.chats[chatID] {
		w.WriteHeader(http.StatusOK)
		return
	}
	command := strings.TrimSpace(update.Message.Text)
	if fields := strings.Fields(command); len(fields) > 0 {
		command = fields[0]
		if mention := strings.IndexByte(command, '@'); mention >= 0 {
			command = command[:mention]
		}
	}
	if command != "/status" && command != "/jobs" && command != "/start" && command != "/help" {
		w.WriteHeader(http.StatusOK)
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO panelio_media.telegram_updates(server_id,update_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, api.serverID, update.ID)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	if tag.RowsAffected() == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM panelio_media.telegram_updates WHERE server_id=$1 AND processed_at<clock_timestamp()-interval '30 days'`, api.serverID); err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	var queued, active, failed int64
	err = tx.QueryRow(ctx, `SELECT
	 (SELECT count(*) FROM panelio_media.storage_jobs WHERE server_id=$1 AND status='queued'),
	 (SELECT count(*) FROM panelio_media.storage_jobs WHERE server_id=$1 AND status='running'),
	 (SELECT count(*) FROM panelio_media.storage_jobs WHERE server_id=$1 AND status='failed')`, api.serverID).Scan(&queued, &active, &failed)
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	text := "Panelio 媒体服务状态\n存储任务：排队 " + strconv.FormatInt(queued, 10) + " · 传输中 " + strconv.FormatInt(active, 10) + " · 失败 " + strconv.FormatInt(failed, 10)
	if command == "/start" || command == "/help" {
		text = "Panelio Bot 已连接。只读命令：/status、/jobs。文件传输任务可在管理后台查看。"
	}
	if command == "/jobs" {
		var scans, scrapes int64
		err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE kind IN ('scan_full','scan_incremental')),count(*) FILTER(WHERE kind='scrape') FROM panelio_media.catalog_jobs WHERE server_id=$1 AND status IN ('queued','running')`, api.serverID).Scan(&scans, &scrapes)
		if err != nil {
			writeError(w, 503, "database_unavailable")
			return
		}
		text += "\n媒体扫描：" + strconv.FormatInt(scans, 10) + " · 刮削：" + strconv.FormatInt(scrapes, 10)
	}
	_, err = tx.Exec(ctx, `INSERT INTO panelio_media.telegram_outbox(server_id,chat_id,message_text,dedupe_key) VALUES($1,$2,$3,$4) ON CONFLICT(server_id,dedupe_key) DO NOTHING`, api.serverID, chatID, text, "telegram-update:"+strconv.FormatInt(update.ID, 10))
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeError(w, 503, "database_unavailable")
		return
	}
	w.WriteHeader(http.StatusOK)
}
func (api *mediaAPI) queueTelegram(ctx context.Context, tx pgx.Tx, dedupeKey, text string) error {
	runtime := api.integrationSnapshot()
	telegram := runtime.telegram
	if telegram == nil || !telegram.enabled() {
		return nil
	}
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT revision FROM panelio_media.integration_revisions WHERE server_id=$1 FOR SHARE`, api.serverID).Scan(&revision); err != nil {
		return err
	}
	if revision != runtime.revision {
		return errors.New("notification configuration changed")
	}
	for chatID := range telegram.chats {
		if _, err := tx.Exec(ctx, `INSERT INTO panelio_media.telegram_outbox(server_id,chat_id,message_text,dedupe_key) VALUES($1,$2,$3,$4) ON CONFLICT(server_id,dedupe_key) DO NOTHING`, api.serverID, chatID, text, dedupeKey+":"+chatID); err != nil {
			return err
		}
	}
	return nil
}
