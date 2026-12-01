package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
)

func googleNetworkCheck(ctx context.Context, host string) error {
	if !googleDownloadHost(host) {
		return errGoogleHost
	}
	network := newGoogleNetwork(true)
	defer network.closeIdleConnections()
	err := network.refresh(ctx, host)
	if outputErr := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"metric": "verified_tls_connect_latency", "throughput_tested": false, "hosts": network.status(),
	}); outputErr != nil {
		return errors.New("could not write Google network diagnostic")
	}
	return err
}

func (api *mediaAPI) googleNetworkStatus(w http.ResponseWriter, r *http.Request, user mediaUser) {
	hosts := []googleHostStatus{}
	enabled := api.googleNetwork != nil && api.googleNetwork.enabled
	if api.googleNetwork != nil {
		hosts = api.googleNetwork.status()
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "scope": "node_network_component",
		"metric": "verified_tls_connect_latency", "throughput_tested": false, "hosts": hosts})
}

func (api *mediaAPI) probeGoogleNetwork(w http.ResponseWriter, r *http.Request, user mediaUser) {
	var input struct {
		Host string `json:"host"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !googleDownloadHost(input.Host) {
		writeError(w, http.StatusBadRequest, "invalid_google_download_host")
		return
	}
	if api.googleNetwork == nil || !api.googleNetwork.enabled {
		writeError(w, http.StatusConflict, "google_optimization_disabled")
		return
	}
	err := api.googleNetwork.refresh(r.Context(), input.Host)
	if errors.Is(err, errGoogleCooldown) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "google_probe_cooldown")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "google_probe_failed")
		return
	}
	api.googleNetworkStatus(w, r, user)
}
