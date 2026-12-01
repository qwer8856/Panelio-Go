package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/redis/go-redis/v9"
)

var loginLimitScript = redis.NewScript(`
local attempts = redis.call('INCR', KEYS[1])
if attempts == 1 then
    redis.call('PEXPIRE', KEYS[1], 60000)
end
return attempts
`)

func openRedis(rawURL string) (*redis.Client, error) {
	if rawURL == "" {
		return nil, nil
	}
	config, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, errors.New("invalid Redis configuration")
	}
	config.DialTimeout = time.Second
	config.ReadTimeout = time.Second
	config.WriteTimeout = time.Second
	config.PoolTimeout = 500 * time.Millisecond
	config.ContextTimeoutEnabled = true
	config.MaxRetries = -1
	config.PoolSize = 8
	return redis.NewClient(config), nil
}

func (api *mediaAPI) checkLogin(parent context.Context, remote string) (bool, error) {
	if api.redis == nil {
		return api.allowLogin(remote), nil
	}
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	// Scope rate limits to the server and hash addresses in temporary keys.
	sum := sha256.Sum256([]byte(host))
	key := fmt.Sprintf("panelio:media:%d:login:%x", api.serverID, sum)
	ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
	defer cancel()
	attempts, err := loginLimitScript.Run(ctx, api.redis, []string{key}).Int64()
	if err != nil {
		return false, errors.New("shared login limiter unavailable")
	}
	return attempts <= 10, nil
}
