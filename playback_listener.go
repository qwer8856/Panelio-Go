package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Only Emby paths are case insensitive. Management assets and native API paths keep
// their original spelling; query values and authorization tokens are never changed.
func normalizeEmbyRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isEmbyPath(r.URL.Path) {
			clone := r.Clone(r.Context())
			copyURL := *r.URL
			copyURL.Path = strings.ToLower(copyURL.Path)
			copyURL.RawPath = ""
			clone.URL = &copyURL
			r = clone
		}
		next.ServeHTTP(w, r)
	})
}

func isEmbyPath(value string) bool {
	parts := strings.Split(strings.ToLower(strings.TrimPrefix(value, "/")), "/")
	return len(parts) > 0 && allowedFilter(parts[0], "emby", "system", "users", "items", "videos", "sessions", "shows")
}

func isPlaybackPath(value string) bool {
	return isEmbyPath(value) || (strings.HasPrefix(value, "/api/v1/strm/") && strings.HasSuffix(value, "/stream")) ||
		(strings.HasPrefix(value, "/api/v1/items/") && strings.HasSuffix(value, "/stream"))
}

func (api *mediaAPI) managementHandler() http.Handler {
	next := api.handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPlaybackPath(r.URL.Path) {
			writeError(w, http.StatusNotFound, "use_playback_port")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (api *mediaAPI) playbackHandler() http.Handler {
	mux := http.NewServeMux()
	api.registerEmbyRoutes(mux)
	mux.HandleFunc("GET /api/v1/strm/{export}/{id}/stream", api.strmStream)
	mux.HandleFunc("GET /api/v1/items/{id}/stream", api.protect(false, api.stream))
	for _, route := range []string{"/health", "/healthz", "/readyz"} {
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			if err := api.ready(r.Context()); err != nil {
				writeError(w, 503, "dependencies_unavailable")
				return
			}
			writeJSON(w, 200, map[string]string{"status": "ready"})
		})
	}
	return api.observeHTTP(api.identifyEntry(normalizeEmbyRequests(mux)))
}

func playbackAddress(base string, port int) (string, error) {
	if base == "" {
		base = "0.0.0.0:6097"
	}
	host, original, err := net.SplitHostPort(base)
	if err != nil {
		return "", errors.New("invalid PANELIO_MEDIA_PLAYBACK_LISTEN address")
	}
	if port == 0 {
		port, err = strconv.Atoi(original)
	}
	if err != nil || port < 1024 || port > 65535 {
		return "", errors.New("playback port must be between 1024 and 65535")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func listenPort(value string) string {
	_, port, _ := net.SplitHostPort(value)
	return port
}

func (api *mediaAPI) listenerStatus(config playbackSettings) map[string]any {
	desired, _ := playbackAddress(api.playbackBaseListen, config.ListenPort)
	return map[string]any{"web_listen": api.webListen, "playback_listen": api.playbackListen,
		"configured_listen": desired, "restart_required": api.playbackListen != "" && desired != api.playbackListen}
}

func (api *mediaAPI) playbackUpstream(ctx context.Context) string {
	address := api.playbackListen
	if address == "" {
		config, _, err := api.playbackConfig(ctx)
		if err == nil {
			address, _ = playbackAddress(api.playbackBaseListen, config.ListenPort)
		}
	}
	port := listenPort(address)
	if port == "" {
		port = "6097"
	}
	return "http://panelio-go:" + port + "/"
}

// Bind both sockets before starting either server. A conflict fails startup without
// leaving a healthy management service whose playback listener never opened.
func serveMediaListeners(ctx context.Context, webAddress, playbackAddress string, webHandler, playbackHandler http.Handler) error {
	web, err := net.Listen("tcp", webAddress)
	if err != nil {
		return fmt.Errorf("could not bind management listener %s: %w", webAddress, err)
	}
	defer web.Close()
	playback, err := net.Listen("tcp", playbackAddress)
	if err != nil {
		return fmt.Errorf("could not bind playback listener %s: %w", playbackAddress, err)
	}
	defer playback.Close()
	servers := []*http.Server{}
	for _, handler := range []http.Handler{webHandler, playbackHandler} {
		servers = append(servers, &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10})
	}
	results := make(chan error, 2)
	go func() { results <- servers[0].Serve(web) }()
	go func() { results <- servers[1].Serve(playback) }()
	var result error
	select {
	case <-ctx.Done():
	case result = <-results:
	}
	deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{}, 2)
	for _, server := range servers {
		go func(s *http.Server) {
			if s.Shutdown(deadline) != nil {
				_ = s.Close()
			}
			done <- struct{}{}
		}(server)
	}
	<-done
	<-done
	if errors.Is(result, http.ErrServerClosed) {
		return nil
	}
	return result
}

// A dedicated playback URL can differ from the admin/TG public URL.
func (api *mediaAPI) playbackPublicAddress(ctx context.Context) string {
	config, _, err := api.playbackConfig(ctx)
	if err != nil {
		return ""
	}
	if config.PublicURL != "" {
		return config.PublicURL
	}
	return api.publicAddress(ctx)
}

func validPlaybackPublicURL(value string) bool {
	if value == "" {
		return true
	}
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil &&
		parsed.RawQuery == "" && parsed.Fragment == "" && parsed.RawPath == "" && parsed.Opaque == "" &&
		!strings.ContainsAny(value, "\r\n\\")
}
