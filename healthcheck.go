package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

// A built-in readiness probe keeps the runtime image independent of curl/wget.
func checkLocalHealth(parent context.Context, listen string) error {
	if listen == "" {
		listen = "127.0.0.1:8097"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return errors.New("invalid healthcheck listen address")
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	if host == "::" {
		host = "::1"
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/readyz", nil)
	if err != nil {
		return errors.New("could not prepare readiness request")
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, ResponseHeaderTimeout: 2 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return errors.New("media service is not ready")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	var result struct {
		Status string `json:"status"`
	}
	if err != nil || len(data) > 4096 || response.StatusCode != http.StatusOK || json.Unmarshal(data, &result) != nil || result.Status != "ready" {
		return errors.New("media service is not ready")
	}
	return nil
}
