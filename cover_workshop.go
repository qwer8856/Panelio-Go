package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type coverScene struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Group    string `json:"group"`
	Slots    int    `json:"slots"`
	Animated bool   `json:"animated"`
}

var coverScenes = []coverScene{
	{"overture", "序幕", "动态剧场", 6, true}, {"screen", "巨幕", "动态剧场", 4, true}, {"signal", "404 信号", "动态剧场", 4, true}, {"slant", "预告斜幕", "动态剧场", 4, true}, {"arc", "环幕剧场", "动态剧场", 6, true}, {"depth", "景深叠卡", "动态剧场", 5, true}, {"detail", "详情橱窗", "动态剧场", 6, true}, {"fan", "扇面画廊", "动态剧场", 8, true},
	{"blinds", "立体百叶", "海报动效", 4, true}, {"split", "对开色块", "海报动效", 4, true}, {"arch", "月洞拱龛", "海报动效", 4, true}, {"gallery", "展墙画廊", "海报动效", 5, true},
	{"film", "胶片放映", "原创精选", 5, true}, {"vinyl", "黑胶唱盘", "原创精选", 4, true}, {"aurora", "极光棱镜", "原创精选", 4, true}, {"polaroid", "拍立得影集", "原创精选", 5, true},
	{"gold", "鎏金剧场", "经典展台", 5, false}, {"glass", "光影画廊", "经典展台", 4, false}, {"diagonal", "斜影画卷", "经典展台", 9, false}, {"spotlight", "聚光展台", "经典展台", 5, false}, {"paper", "纸上光廊", "经典展台", 5, false}, {"jade", "青曜影墙", "经典展台", 5, false},
}

type coverSlot struct {
	Path    string `json:"path"`
	AssetID int64  `json:"asset_id"`
	Title   string `json:"title"`
}
type coverRotation struct {
	Enabled          bool     `json:"enabled"`
	Strategy         string   `json:"strategy"`
	WindowDays       int      `json:"window_days"`
	IntervalHours    int      `json:"interval_hours"`
	Top              int      `json:"top"`
	Mode             string   `json:"mode"`
	Scenes           []string `json:"scenes"`
	VirtualLibraryID int64    `json:"virtual_library_id"`
}
type coverDesign struct {
	Title        string        `json:"title"`
	Subtitle     string        `json:"subtitle"`
	ShowSubtitle bool          `json:"show_subtitle"`
	ShowBadge    bool          `json:"show_badge"`
	ShowLogo     bool          `json:"show_logo"`
	Scene        string        `json:"scene"`
	SceneAssetID int64         `json:"scene_asset_id"`
	LogoAssetID  int64         `json:"logo_asset_id"`
	Slots        []coverSlot   `json:"slots"`
	Tone         string        `json:"tone"`
	Accent       string        `json:"accent"`
	Font         string        `json:"font"`
	TitleScale   int           `json:"title_scale"`
	Texture      int           `json:"texture"`
	Light        int           `json:"light"`
	Animated     bool          `json:"animated"`
	Rotation     coverRotation `json:"rotation"`
}

func defaultCoverDesign(name string) coverDesign {
	return coverDesign{Title: name, Subtitle: "CURATED COLLECTION", ShowSubtitle: true, Scene: "gold", Tone: "gold", Accent: "#e8bc6b", Font: "serif", TitleScale: 100, Texture: 68, Light: 74, Slots: []coverSlot{}, Rotation: coverRotation{Strategy: "watching", WindowDays: 7, IntervalHours: 24, Top: 30, Mode: "fixed", Scenes: []string{}}}
}
func coverSceneByID(id string) (coverScene, bool) {
	for _, s := range coverScenes {
		if s.ID == id {
			return s, true
		}
	}
	if id == "custom" {
		return coverScene{id, "自定义场景", "自定义场景", 5, false}, true
	}
	return coverScene{}, false
}
func validCoverDesign(c coverDesign) bool {
	if _, ok := coverSceneByID(c.Scene); !ok {
		return false
	}
	if len(c.Title) > 200 || len(c.Subtitle) > 300 || len(c.Slots) > 9 || c.TitleScale < 50 || c.TitleScale > 160 || c.Texture < 0 || c.Texture > 100 || c.Light < 0 || c.Light > 100 || !regexpHexColor.MatchString(c.Accent) || !allowedFilter(c.Font, "serif", "sans", "cinema") {
		return false
	}
	if c.Scene == "custom" && c.SceneAssetID < 1 {
		return false
	}
	for _, s := range c.Slots {
		if s.AssetID < 0 || s.Path != "" && !picturePattern.MatchString(s.Path) || len(s.Title) > 512 {
			return false
		}
	}
	rot := c.Rotation
	if rot.Enabled {
		if !allowedFilter(rot.Strategy, "watching", "rating", "latest", "release", "virtual", "random") || rot.WindowDays < 1 || rot.WindowDays > 366 || !allowedInt(rot.IntervalHours, 6, 12, 24, 72, 168) || !allowedInt(rot.Top, 15, 30, 50, 100) || !allowedFilter(rot.Mode, "fixed", "sequence", "random") {
			return false
		}
		if rot.Strategy == "virtual" && rot.VirtualLibraryID < 1 {
			return false
		}
	}
	if len(rot.Scenes) > 22 {
		return false
	}
	for _, s := range rot.Scenes {
		if _, ok := coverSceneByID(s); !ok || s == "custom" {
			return false
		}
	}
	return true
}
func allowedInt(value int, choices ...int) bool {
	for _, n := range choices {
		if n == value {
			return true
		}
	}
	return false
}
func coverGIFBudget(data []byte) bool {
	if len(data) < 13 {
		return false
	}
	pos := 13
	packed := data[10]
	if packed&128 != 0 {
		pos += 3 * (1 << ((packed & 7) + 1))
	}
	frames := 0
	pixels := int64(0)
	skipBlocks := func() bool {
		for {
			if pos >= len(data) {
				return false
			}
			size := int(data[pos])
			pos++
			if size == 0 {
				return true
			}
			pos += size
			if pos > len(data) {
				return false
			}
		}
	}
	for pos < len(data) {
		tag := data[pos]
		pos++
		switch tag {
		case 0x3b:
			return frames > 0
		case 0x21:
			pos++
			if pos > len(data) || !skipBlocks() {
				return false
			}
		case 0x2c:
			if pos+9 > len(data) {
				return false
			}
			w := int(data[pos+4]) | int(data[pos+5])<<8
			h := int(data[pos+6]) | int(data[pos+7])<<8
			pixels += int64(w) * int64(h)
			frames++
			if frames > 120 || pixels > 80_000_000 {
				return false
			}
			flag := data[pos+8]
			pos += 9
			if flag&128 != 0 {
				pos += 3 * (1 << ((flag & 7) + 1))
			}
			pos++
			if pos > len(data) || !skipBlocks() {
				return false
			}
		default:
			return false
		}
	}
	return false
}

// This is shared by SVG generation and strict user input validation.
var regexpHexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

type coverLimitedWriter struct {
	writer    io.Writer
	remaining int
}

func (w *coverLimitedWriter) Write(p []byte) (int, error) {
	size := len(p)
	if w.remaining > 0 {
		n := min(len(p), w.remaining)
		_, _ = w.writer.Write(p[:n])
		w.remaining -= n
	}
	return size, nil
}

func (api *mediaAPI) getCoverDesign(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var name string
	var libraryRevision int64
	err := api.db.QueryRow(ctx, `SELECT name,revision FROM panelio_media.libraries WHERE server_id=$1 AND id=$2`, api.serverID, id).Scan(&name, &libraryRevision)
	if catalogError(w, err) {
		return
	}
	config := defaultCoverDesign(name)
	var raw []byte
	var revision int64
	status := ""
	cursor := 0
	err = api.db.QueryRow(ctx, `SELECT config,revision,status,rotation_cursor FROM panelio_media.library_cover_designs WHERE server_id=$1 AND library_id=$2`, api.serverID, id).Scan(&raw, &revision, &status, &cursor)
	if err == nil {
		err = json.Unmarshal(raw, &config)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) && catalogError(w, err) {
		return
	}
	rows, err := api.db.Query(ctx, `SELECT id,kind,mime,octet_length(content) AS size_bytes FROM panelio_media.library_cover_assets WHERE server_id=$1 AND library_id=$2 ORDER BY id`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	assets, err := pgx.CollectRows(rows, pgx.RowToMap)
	if catalogError(w, err) {
		return
	}
	posters, _, err := api.queryLibraryWorks(ctx, id, "", "rating", false, false, 120, 0)
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"config": config, "revision": revision, "library_revision": libraryRevision, "status": status, "rotation_cursor": cursor, "scenes": coverScenes, "assets": assets, "posters": posters})
	}
}
func (api *mediaAPI) saveCoverDesign(ctx context.Context, tx pgx.Tx, id, revision int64, c coverDesign) error {
	data, _ := json.Marshal(c)
	var got int64
	if revision == 0 {
		return tx.QueryRow(ctx, `INSERT INTO panelio_media.library_cover_designs(server_id,library_id,config,rotate_enabled) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING revision`, api.serverID, id, data, c.Rotation.Enabled).Scan(&got)
	}
	return tx.QueryRow(ctx, `UPDATE panelio_media.library_cover_designs SET config=$4,rotate_enabled=$5,revision=revision+1,next_rotation_at=clock_timestamp()+$6*interval '1 hour',owner_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),status='' WHERE server_id=$1 AND library_id=$2 AND revision=$3 RETURNING revision`, api.serverID, id, revision, data, c.Rotation.Enabled, max(c.Rotation.IntervalHours, 1)).Scan(&got)
}
func (api *mediaAPI) putCoverDesign(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Config   coverDesign `json:"config"`
		Revision int64       `json:"revision"`
	}
	if !decodeJSONLimit(w, r, &input, 16<<10) {
		return
	}
	if !validCoverDesign(input.Config) {
		writeError(w, 400, "invalid_cover_design")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tx, err := api.db.Begin(ctx)
	if catalogError(w, err) {
		return
	}
	defer tx.Rollback(ctx)
	err = api.validateCoverAssets(ctx, tx, id, input.Config)
	if catalogError(w, err) {
		return
	}
	err = api.saveCoverDesign(ctx, tx, id, input.Revision, input.Config)
	if err == nil {
		err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "library_cover_configured")
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if !catalogError(w, err) {
		writeJSON(w, 200, map[string]any{"revision": input.Revision + 1})
	}
}
func (api *mediaAPI) validateCoverAssets(ctx context.Context, tx pgx.Tx, id int64, c coverDesign) error {
	ids := []int64{}
	if c.SceneAssetID > 0 {
		ids = append(ids, c.SceneAssetID)
	}
	if c.LogoAssetID > 0 {
		ids = append(ids, c.LogoAssetID)
	}
	for _, s := range c.Slots {
		if s.AssetID > 0 {
			ids = append(ids, s.AssetID)
		}
	}
	for _, asset := range ids {
		var got int64
		if err := tx.QueryRow(ctx, `SELECT id FROM panelio_media.library_cover_assets WHERE server_id=$1 AND library_id=$2 AND id=$3`, api.serverID, id, asset).Scan(&got); err != nil {
			return err
		}
	}
	return nil
}
func decodeCoverAsset(dataURL string) ([]byte, string, error) {
	parts := strings.SplitN(dataURL, ",", 2)
	if len(parts) != 2 || len(parts[1]) > base64.StdEncoding.EncodedLen(8<<20) || !allowedFilter(parts[0], "data:image/png;base64", "data:image/jpeg;base64", "data:image/gif;base64") {
		return nil, "", errors.New("invalid cover asset")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(parts[1])
	if err != nil || len(data) == 0 || len(data) > 8<<20 {
		return nil, "", errors.New("invalid cover asset")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return nil, "", errors.New("invalid cover dimensions")
	}
	if format == "gif" {
		if !coverGIFBudget(data) {
			return nil, "", errors.New("animated cover too large")
		}
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil || len(frames.Image) > 120 || int64(config.Width)*int64(config.Height)*int64(len(frames.Image)) > 80_000_000 {
			return nil, "", errors.New("animated cover too large")
		}
	}
	return data, "image/" + format, nil
}
func (api *mediaAPI) uploadCoverAsset(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Kind     string `json:"kind"`
		Data     string `json:"data_url"`
		Revision int64  `json:"revision"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 12<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || !allowedFilter(input.Kind, "poster", "scene", "logo", "cover") {
		writeError(w, 400, "invalid_cover_asset")
		return
	}
	data, mime, err := decodeCoverAsset(input.Data)
	if err != nil {
		writeError(w, 400, "invalid_cover_asset")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	if input.Kind == "cover" {
		tag, err := api.db.Exec(ctx, `UPDATE panelio_media.libraries SET cover_url='',cover_content=$4,cover_type=$5,revision=revision+1 WHERE server_id=$1 AND id=$2 AND revision=$3`, api.serverID, id, input.Revision, data, mime)
		if catalogError(w, err) {
			return
		}
		if tag.RowsAffected() != 1 {
			writeError(w, 409, "catalog_state_conflict")
			return
		}
		writeJSON(w, 200, map[string]any{"revision": input.Revision + 1})
		return
	}
	var asset int64
	err = api.db.QueryRow(ctx, `INSERT INTO panelio_media.library_cover_assets(server_id,library_id,kind,content,mime) SELECT $1,$2,$3,$4,$5 WHERE EXISTS(SELECT 1 FROM panelio_media.libraries WHERE server_id=$1 AND id=$2) AND (SELECT count(*) FROM panelio_media.library_cover_assets WHERE server_id=$1 AND library_id=$2)<64 RETURNING id`, api.serverID, id, input.Kind, data, mime).Scan(&asset)
	if !catalogError(w, err) {
		writeJSON(w, 201, map[string]any{"id": asset, "kind": input.Kind, "mime": mime})
	}
}
func (api *mediaAPI) getCoverAsset(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	asset, err := strconv.ParseInt(r.PathValue("asset"), 10, 64)
	if err != nil || asset < 1 {
		writeError(w, 400, "invalid_cover_asset")
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	var data []byte
	var mime string
	err = api.db.QueryRow(ctx, `SELECT content,mime FROM panelio_media.library_cover_assets WHERE server_id=$1 AND library_id=$2 AND id=$3`, api.serverID, id, asset).Scan(&data, &mime)
	if !catalogError(w, err) {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Write(data)
	}
}

func (api *mediaAPI) coverAssetData(ctx context.Context, library, id int64) (string, error) {
	var data []byte
	var mime string
	err := api.db.QueryRow(ctx, `SELECT content,mime FROM panelio_media.library_cover_assets WHERE server_id=$1 AND library_id=$2 AND id=$3`, api.serverID, library, id).Scan(&data, &mime)
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), err
}
func (api *mediaAPI) coverPosterData(ctx context.Context, slot coverSlot, library int64) (string, error) {
	if slot.AssetID > 0 {
		return api.coverAssetData(ctx, library, slot.AssetID)
	}
	if !picturePattern.MatchString(slot.Path) {
		return "", nil
	}
	key := cacheKey("w342" + slot.Path)
	if data, hit := api.readDiskCache("images", key, 30*24*time.Hour); hit {
		return "data:" + http.DetectContentType(data) + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://image.tmdb.org/t/p/w342"+slot.Path, nil)
	if err != nil {
		return "", err
	}
	client := api.imageHTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", errors.New("poster unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		return "", errors.New("poster too large")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return "", errors.New("poster invalid")
	}
	_ = api.writeDiskCache("images", key, data, 256<<20, 30*24*time.Hour)
	return "data:" + http.DetectContentType(data) + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

func coverSVG(c coverDesign, images []string, sceneImage, logo string, frame int) string {
	colors := map[string][2]string{"gold": {"#1c160e", "#9b7840"}, "jade": {"#082e2e", "#3c8f79"}, "indigo": {"#151c47", "#7276a8"}, "neon": {"#180b40", "#9949d4"}, "red": {"#381321", "#b86679"}, "night": {"#080f1b", "#34445b"}, "paper": {"#efede5", "#bdad93"}}
	tone, ok := colors[c.Tone]
	if !ok {
		tone = colors["gold"]
	}
	if c.Scene == "paper" || c.Scene == "polaroid" || c.Scene == "gallery" {
		tone = colors["paper"]
	}
	foreground := "#f8f5ec"
	if tone == colors["paper"] {
		foreground = "#33302b"
	}
	font := map[string]string{"serif": "WenQuanYi Zen Hei,DejaVu Serif,serif", "sans": "WenQuanYi Zen Hei,DejaVu Sans,sans-serif", "cinema": "WenQuanYi Zen Hei,DejaVu Sans,sans-serif"}[c.Font]
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="1920" height="1080" viewBox="0 0 1920 1080"><defs><linearGradient id="bg" x2="1" y2="1"><stop stop-color="%s"/><stop offset="1" stop-color="%s"/></linearGradient><radialGradient id="light"><stop stop-color="%s" stop-opacity=".5"/><stop offset="1" stop-color="%s" stop-opacity="0"/></radialGradient><linearGradient id="shade" x2="0" y2="1"><stop stop-color="#000" stop-opacity="0"/><stop offset="1" stop-color="#000" stop-opacity=".7"/></linearGradient></defs><rect width="1920" height="1080" fill="url(#bg)"/><ellipse cx="1300" cy="100" rx="1000" ry="750" fill="url(#light)" opacity="%.2f"/>`, tone[0], tone[1], c.Accent, c.Accent, float64(c.Light)/100)
	if sceneImage != "" {
		fmt.Fprintf(&b, `<image xlink:href="%s" width="1920" height="1080" preserveAspectRatio="xMidYMid slice"/>`, sceneImage)
	}
	if c.Scene == "signal" {
		fmt.Fprintf(&b, `<text x="100" y="450" fill="%s" opacity=".18" font-size="480" font-family="DejaVu Sans" font-weight="bold">404</text>`, c.Accent)
	}
	if c.Scene == "aurora" {
		for i := 0; i < 4; i++ {
			fmt.Fprintf(&b, `<ellipse cx="%d" cy="%d" rx="650" ry="150" fill="%s" opacity=".1" transform="rotate(-25 960 540)"/>`, 300+i*450, 200+i*170, c.Accent)
		}
	}
	n := len(images)
	if n == 0 {
		n = 5
		images = make([]string, n)
	}
	poster := func(i int, x, y, w, h, angle float64) {
		index := (i + frame/2) % len(images)
		data := images[index]
		fmt.Fprintf(&b, `<g transform="rotate(%.2f %.2f %.2f)"><rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="8" fill="#030711" opacity=".4"/>`, angle, x+w/2, y+h/2, x+10, y+16, w, h)
		if c.Scene == "polaroid" || c.Scene == "gallery" {
			fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="4" fill="#f6f3e9"/>`, x-14, y-14, w+28, h+55)
		}
		if data != "" {
			fmt.Fprintf(&b, `<image xlink:href="%s" x="%.2f" y="%.2f" width="%.2f" height="%.2f" preserveAspectRatio="xMidYMid slice"/>`, data, x, y, w, h)
		} else {
			fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="%s" opacity=".6"/><text x="%.2f" y="%.2f" fill="%s" font-size="45" font-family="%s" text-anchor="middle">Panelio</text>`, x, y, w, h, c.Accent, x+w/2, y+h/2, foreground, font)
		}
		fmt.Fprintf(&b, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" fill="none" stroke="#fff" stroke-opacity=".25"/></g>`, x, y, w, h)
	}
	switch c.Scene {
	case "screen", "detail", "signal", "slant":
		poster(0, 720, 60, 1140, 760, 0)
		if c.Scene == "detail" {
			for i := 0; i < min(n, 5); i++ {
				poster(i, 740+float64(i)*210, 850, 185, 160, 0)
			}
		} else {
			for i := 1; i < min(n, 4); i++ {
				poster(i, 1040+float64(i-1)*250, 750, 200, 270, float64(i-2)*5)
			}
		}
	case "split", "arch", "blinds", "vinyl":
		if c.Scene == "vinyl" {
			fmt.Fprintf(&b, `<circle cx="1360" cy="540" r="390" fill="#090c12"/><circle cx="1360" cy="540" r="230" fill="none" stroke="%s" stroke-width="2"/><circle cx="1360" cy="540" r="24" fill="%s"/>`, c.Accent, c.Accent)
			poster(0, 800, 170, 440, 660, -5)
		} else {
			poster(0, 850, 80, 800, 920, 0)
			if c.Scene == "blinds" {
				for i := 0; i < 12; i++ {
					fmt.Fprintf(&b, `<rect x="%d" y="80" width="8" height="920" fill="#000" opacity=".4"/>`, 850+i*67)
				}
			}
			if c.Scene == "arch" {
				fmt.Fprintf(&b, `<path d="M790 1030V420A460 460 0 0 1 1710 420V1030" fill="none" stroke="%s" stroke-width="100"/>`, tone[0])
			}
		}
	case "diagonal", "jade":
		for i := 0; i < n; i++ {
			poster(i, 620+float64(i%3)*400, -110+float64(i/3)*390, 350, 520, -15)
		}
	case "fan", "arc":
		for i := 0; i < n; i++ {
			v := float64(i) - float64(n-1)/2
			poster(i, 1050+v*140, 300+math.Abs(v)*24, 290, 435, v*9)
		}
	case "depth", "glass", "aurora", "polaroid":
		for i := n - 1; i >= 0; i-- {
			v := float64(i)
			poster(i, 870+v*90, 180+v*38, 540-v*38, 740-v*50, (v-float64(n-1)/2)*5)
		}
	case "overture":
		for i := 0; i < n; i++ {
			poster(i, 740+float64(i)*170, 130+float64(i%2)*70, 180, 760, 0)
		}
	case "film":
		fmt.Fprintf(&b, `<rect x="610" y="100" width="1310" height="880" fill="#070707"/>`)
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&b, `<rect x="%d" y="120" width="35" height="30" rx="4" fill="%s"/><rect x="%d" y="930" width="35" height="30" rx="4" fill="%s"/>`, 630+i*65, tone[1], 630+i*65, tone[1])
		}
		for i := 0; i < min(n, 5); i++ {
			poster(i, 650+float64(i)*280, 180, 250, 710, 0)
		}
	default:
		for i := 0; i < n; i++ {
			v := float64(i)
			h := 550 + v*60
			w := h * 2 / 3
			x := 710 + v*190
			y := 870 - h
			angle := 0.
			if c.Scene == "paper" || c.Scene == "gallery" {
				h = 590
				w = 390
				x = 700 + v*240
				y = 170 + float64(i%2)*90
				angle = float64(i%3-1) * 3
			}
			poster(i, x, y, w, h, angle)
		}
		if c.Scene == "gold" || c.Scene == "spotlight" {
			fmt.Fprintf(&b, `<path d="M620 890H1900L1790 930H670Z" fill="%s" opacity=".55"/>`, c.Accent)
		}
	}
	fmt.Fprintf(&b, `<rect width="1920" height="1080" fill="url(#shade)" opacity="%.2f"/>`, float64(c.Texture)/100)
	titleSize := int(112 * float64(c.TitleScale) / 100)
	if len([]rune(c.Title)) > 7 {
		titleSize = int(float64(titleSize) * .73)
	}
	titleY := 590
	if c.Scene == "screen" || c.Scene == "detail" {
		titleY = 510
	}
	weight := "400"
	if c.Font == "cinema" {
		weight = "900"
	}
	fmt.Fprintf(&b, `<text x="100" y="%d" fill="%s" font-family="%s" font-weight="%s" font-size="%d" letter-spacing="6">%s</text>`, titleY, foreground, font, weight, titleSize, html.EscapeString(c.Title))
	if c.ShowSubtitle {
		fmt.Fprintf(&b, `<text x="105" y="%d" fill="%s" font-family="DejaVu Sans" font-size="23" letter-spacing="6">%s</text>`, titleY+64, c.Accent, html.EscapeString(c.Subtitle))
	}
	if c.ShowBadge {
		fmt.Fprintf(&b, `<text x="105" y="110" fill="%s" font-family="%s" font-size="20" letter-spacing="7">CURATED MEDIA LIBRARY</text>`, foreground, font)
	}
	if c.ShowLogo {
		if logo != "" {
			fmt.Fprintf(&b, `<image xlink:href="%s" x="110" y="900" width="220" height="90" preserveAspectRatio="xMinYMid meet"/>`, logo)
		} else {
			fmt.Fprintf(&b, `<text x="110" y="980" fill="%s" font-family="DejaVu Sans" font-size="30" font-weight="bold">▶ Panelio</text>`, foreground)
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func (api *mediaAPI) generateCover(ctx context.Context, library int64, c coverDesign, format string, width int) ([]byte, string, error) {
	images := []string{}
	for _, slot := range c.Slots {
		data, err := api.coverPosterData(ctx, slot, library)
		if err != nil {
			return nil, "", &providerError{Code: "cover_poster_unavailable"}
		}
		images = append(images, data)
	}
	sceneImage, logo := "", ""
	var err error
	if c.SceneAssetID > 0 {
		sceneImage, err = api.coverAssetData(ctx, library, c.SceneAssetID)
		if err != nil {
			return nil, "", err
		}
	}
	if c.LogoAssetID > 0 {
		logo, err = api.coverAssetData(ctx, library, c.LogoAssetID)
		if err != nil {
			return nil, "", err
		}
	}
	if format == "svg" {
		return []byte(coverSVG(c, images, sceneImage, logo, 0)), "image/svg+xml", nil
	}
	dir, err := os.MkdirTemp("", "panelio-cover-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	render := func(frame int, target string, w int) error {
		svg := coverSVG(c, images, sceneImage, logo, frame)
		source := filepath.Join(dir, "frame.svg")
		if err := os.WriteFile(source, []byte(svg), 0600); err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-y", "-i", source, "-vf", fmt.Sprintf("scale=%d:%d", w, w*9/16), "-frames:v", "1", "-threads", "1", target)
		var stderr bytes.Buffer
		cmd.Stderr = &coverLimitedWriter{writer: &stderr, remaining: 4096}
		if err := cmd.Run(); err != nil {
			return &providerError{Code: "cover_render_failed"}
		}
		return nil
	}
	if format == "gif" {
		out := &gif.GIF{LoopCount: 0}
		for frame := 0; frame < 12; frame++ {
			target := filepath.Join(dir, "frame.png")
			if err = render(frame, target, min(width, 960)); err != nil {
				return nil, "", err
			}
			f, e := os.Open(target)
			if e != nil {
				return nil, "", e
			}
			img, _, e := image.Decode(f)
			f.Close()
			if e != nil {
				return nil, "", e
			}
			p := image.NewPaletted(img.Bounds(), palette.Plan9)
			draw.FloydSteinberg.Draw(p, p.Bounds(), img, image.Point{})
			out.Image = append(out.Image, p)
			out.Delay = append(out.Delay, 12)
			out.Disposal = append(out.Disposal, gif.DisposalNone)
		}
		var data bytes.Buffer
		if err = gif.EncodeAll(&data, out); err != nil {
			return nil, "", err
		}
		if data.Len() > 16<<20 {
			return nil, "", &providerError{Code: "cover_output_too_large"}
		}
		return data.Bytes(), "image/gif", nil
	}
	target := filepath.Join(dir, "cover."+format)
	if err = render(0, target, width); err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, "", err
	}
	return data, http.DetectContentType(data), nil
}

func (api *mediaAPI) renderCoverDesign(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	var input struct {
		Config          coverDesign `json:"config"`
		Revision        int64       `json:"revision"`
		LibraryRevision int64       `json:"library_revision"`
		Format          string      `json:"format"`
		Width           int         `json:"width"`
		Apply           bool        `json:"apply"`
	}
	if !decodeJSONLimit(w, r, &input, 16<<10) {
		return
	}
	if !validCoverDesign(input.Config) || !allowedFilter(input.Format, "png", "jpg", "gif", "svg") || input.Apply && input.Format == "svg" || !allowedInt(input.Width, 960, 1920, 2560) {
		writeError(w, 400, "invalid_cover_design")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	data, mime, err := api.generateCover(ctx, id, input.Config, input.Format, input.Width)
	if err != nil {
		writeError(w, 502, "cover_render_failed")
		return
	}
	if input.Apply {
		tx, err := api.db.Begin(ctx)
		if catalogError(w, err) {
			return
		}
		defer tx.Rollback(ctx)
		var revision int64
		err = tx.QueryRow(ctx, `UPDATE panelio_media.libraries SET cover_content=$4,cover_type=$5,cover_url='',revision=revision+1 WHERE server_id=$1 AND id=$2 AND revision=$3 RETURNING revision`, api.serverID, id, input.LibraryRevision, data, mime).Scan(&revision)
		if err == nil {
			err = api.validateCoverAssets(ctx, tx, id, input.Config)
		}
		if err == nil {
			err = api.saveCoverDesign(ctx, tx, id, input.Revision, input.Config)
		}
		if err == nil {
			err = catalogAudit(ctx, tx, api.serverID, user.ID, id, "library_cover_configured")
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if !catalogError(w, err) {
			writeJSON(w, 200, map[string]any{"revision": input.Revision + 1, "library_revision": revision})
		}
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="panelio-library-%d.%s"`, id, input.Format))
	w.Write(data)
}
func (api *mediaAPI) rotateCoverDesign(w http.ResponseWriter, r *http.Request, user mediaUser) {
	id, ok := requestID(w, r)
	if !ok {
		return
	}
	ctx, cancel := databaseContext(r.Context())
	defer cancel()
	tag, err := api.db.Exec(ctx, `UPDATE panelio_media.library_cover_designs SET next_rotation_at=clock_timestamp(),status='queued' WHERE server_id=$1 AND library_id=$2`, api.serverID, id)
	if catalogError(w, err) {
		return
	}
	if tag.RowsAffected() != 1 {
		writeError(w, 409, "cover_design_not_saved")
		return
	}
	writeJSON(w, 202, map[string]any{"status": "queued"})
}
func (api *mediaAPI) runCoverRotations(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	var id, revision, cursor int64
	var raw []byte
	owner := randomID()
	err := api.db.QueryRow(ctx, `UPDATE panelio_media.library_cover_designs SET owner_token=$2,lease_until=clock_timestamp()+interval '5 minutes' WHERE (server_id,library_id)=(SELECT d.server_id,d.library_id FROM panelio_media.library_cover_designs d JOIN panelio_media.libraries l ON l.server_id=d.server_id AND l.id=d.library_id WHERE d.server_id=$1 AND l.enabled AND (d.rotate_enabled OR d.status='queued') AND d.next_rotation_at<=clock_timestamp() AND (d.lease_until IS NULL OR d.lease_until<clock_timestamp()) ORDER BY d.next_rotation_at LIMIT 1 FOR UPDATE OF d SKIP LOCKED) RETURNING library_id,revision,rotation_cursor,config`, api.serverID, owner).Scan(&id, &revision, &cursor, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var c coverDesign
	if json.Unmarshal(raw, &c) != nil || !validCoverDesign(c) {
		return api.coverRotationFailed(ctx, id, owner, "invalid_cover_design")
	}
	library := id
	if c.Rotation.Strategy == "virtual" {
		library = c.Rotation.VirtualLibraryID
	}
	sortKey := map[string]string{"rating": "rating", "latest": "updated", "release": "release", "watching": "rating", "random": "updated", "virtual": "updated"}[c.Rotation.Strategy]
	posters, _, err := api.queryLibraryWorks(ctx, library, "", sortKey, false, false, max(c.Rotation.Top, 15), 0)
	if err != nil {
		return err
	}
	if c.Rotation.Strategy == "watching" {
		posters, err = api.coverPopularWorks(ctx, library, max(c.Rotation.WindowDays, 7), max(c.Rotation.Top, 15))
		if err != nil {
			return err
		}
	}
	c.Slots = nil
	scene, _ := coverSceneByID(c.Scene)
	if c.Rotation.Mode != "fixed" && len(c.Rotation.Scenes) > 0 {
		idx := int(cursor) % len(c.Rotation.Scenes)
		if c.Rotation.Mode == "random" {
			idx = int(time.Now().UnixNano() % int64(len(c.Rotation.Scenes)))
		}
		c.Scene = c.Rotation.Scenes[idx]
		scene, _ = coverSceneByID(c.Scene)
	}
	usable := []map[string]any{}
	for _, p := range posters {
		if image, _ := p["poster_path"].(string); image != "" {
			usable = append(usable, p)
		}
	}
	if len(usable) == 0 {
		return api.coverRotationFailed(ctx, id, owner, "cover_no_posters")
	}
	start := int(cursor) * scene.Slots
	if c.Rotation.Strategy == "random" {
		start = int(time.Now().UnixNano() % int64(len(usable)))
	}
	for n := 0; n < scene.Slots; n++ {
		p := usable[(start+n)%len(usable)]
		c.Slots = append(c.Slots, coverSlot{Path: p["poster_path"].(string), Title: fmt.Sprint(p["title"])})
	}
	format := "png"
	if c.Animated {
		format = "gif"
	}
	data, mime, err := api.generateCover(ctx, id, c, format, 1920)
	if err != nil {
		return api.coverRotationFailed(ctx, id, owner, "cover_render_failed")
	}
	tx, err := api.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var got int64
	err = tx.QueryRow(ctx, `SELECT revision FROM panelio_media.library_cover_designs WHERE server_id=$1 AND library_id=$2 AND revision=$3 AND owner_token=$4 FOR UPDATE`, api.serverID, id, revision, owner).Scan(&got)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE panelio_media.libraries SET cover_content=$3,cover_type=$4,cover_url='',revision=revision+1 WHERE server_id=$1 AND id=$2 AND enabled`, api.serverID, id, data, mime)
	if err != nil {
		return err
	}
	config, _ := json.Marshal(c)
	_, err = tx.Exec(ctx, `UPDATE panelio_media.library_cover_designs SET config=$3,revision=revision+1,rotation_cursor=rotation_cursor+1,status='completed',owner_token=NULL,lease_until=NULL,next_rotation_at=clock_timestamp()+$4*interval '1 hour',updated_at=clock_timestamp() WHERE server_id=$1 AND library_id=$2`, api.serverID, id, config, max(c.Rotation.IntervalHours, 1))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (api *mediaAPI) coverPopularWorks(ctx context.Context, library int64, days, top int) ([]map[string]any, error) {
	rows, err := api.db.Query(ctx, `SELECT w.* FROM (`+libraryWorkSelect+`) w ORDER BY (SELECT count(DISTINCT ps.user_id) FROM panelio_media.playback_sessions ps JOIN panelio_media.library_work_items wi ON wi.server_id=ps.server_id AND wi.item_id=ps.item_id WHERE wi.server_id=$1 AND wi.library_id=$2 AND wi.work_key=w.work_key AND ps.started_at>=clock_timestamp()-$3*interval '1 day') DESC,w.rating DESC,w.work_key LIMIT $4`, api.serverID, library, days, top)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToMap)
}
func (api *mediaAPI) coverRotationFailed(ctx context.Context, id int64, owner, code string) error {
	_, err := api.db.Exec(ctx, `UPDATE panelio_media.library_cover_designs SET owner_token=NULL,lease_until=NULL,status=$4,next_rotation_at=clock_timestamp()+interval '5 minutes' WHERE server_id=$1 AND library_id=$2 AND owner_token=$3`, api.serverID, id, owner, code)
	return err
}
