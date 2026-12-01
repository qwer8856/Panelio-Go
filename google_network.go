package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errGoogleHost     = errors.New("unsupported Google download host")
	errGoogleDisabled = errors.New("Google IP optimization is disabled")
	errGoogleCooldown = errors.New("Google probe is cooling down")
	errGoogleProbe    = errors.New("Google connection probe failed")
)

const googleProbeInterval = time.Minute

type googleCandidate struct {
	IP  netip.Addr
	TTL time.Duration
}

type googleProbeResult struct {
	IP           string  `json:"ip"`
	TLSConnectMS float64 `json:"tls_connect_ms"`
	Success      bool    `json:"success"`
}

type googleHostStatus struct {
	Host       string              `json:"host"`
	Route      string              `json:"route"`
	SelectedIP string              `json:"selected_ip,omitempty"`
	CheckedAt  *time.Time          `json:"checked_at,omitempty"`
	ExpiresAt  *time.Time          `json:"expires_at,omitempty"`
	RetryAt    time.Time           `json:"retry_at"`
	Probing    bool                `json:"probing"`
	Candidates []googleProbeResult `json:"candidates"`
}

// This cache is local to the node: a different egress can have a different best IP.
// It never contains file URLs, OAuth credentials, cookies or account identifiers.
type googleNetwork struct {
	enabled    bool
	mu         sync.RWMutex
	hosts      map[string]googleHostStatus
	transport  *http.Transport
	dnsClient  *http.Client
	tlsConfig  *tls.Config
	lookup     func(context.Context, string) ([]googleCandidate, error)
	probe      func(context.Context, string, netip.Addr) (time.Duration, error)
	dial       func(context.Context, string, string) (net.Conn, error)
	proxy      func(*http.Request) (*url.URL, error)
	probeSlots chan struct{}
}

func googleDownloadHost(host string) bool {
	if host != strings.ToLower(host) || strings.HasSuffix(host, ".") || len(host) > 253 {
		return false
	}
	if host == "drive.usercontent.google.com" {
		return true
	}
	if !strings.HasSuffix(host, ".googleusercontent.com") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func googlePublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func newGoogleNetwork(enabled bool) *googleNetwork {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSHandshakeTimeout = 3 * time.Second
	base.ResponseHeaderTimeout = 10 * time.Second
	base.MaxConnsPerHost = 16
	base.MaxIdleConnsPerHost = 4
	g := &googleNetwork{
		enabled: enabled, hosts: make(map[string]googleHostStatus), transport: base,
		tlsConfig:  &tls.Config{MinVersion: tls.VersionTLS12},
		dial:       (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		proxy:      http.ProxyFromEnvironment,
		probeSlots: make(chan struct{}, 2),
	}
	dnsTransport := base.Clone()
	g.dnsClient = &http.Client{Transport: dnsTransport, Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	g.lookup = g.resolveDoH
	g.probe = func(ctx context.Context, host string, ip netip.Addr) (time.Duration, error) {
		started := time.Now()
		conn, err := g.connectTLS(ctx, host, net.JoinHostPort(ip.String(), "443"))
		if err != nil {
			return 0, err
		}
		_ = conn.Close()
		return time.Since(started), nil
	}
	base.DialTLSContext = g.dialTLS
	return g
}

func (g *googleNetwork) closeIdleConnections() {
	g.transport.CloseIdleConnections()
	g.dnsClient.CloseIdleConnections()
}

func (g *googleNetwork) status() []googleHostStatus {
	g.mu.RLock()
	defer g.mu.RUnlock()
	items := make([]googleHostStatus, 0, len(g.hosts))
	for _, item := range g.hosts {
		item.Candidates = append([]googleProbeResult{}, item.Candidates...)
		if item.SelectedIP != "" && (item.ExpiresAt == nil || !time.Now().Before(*item.ExpiresAt)) {
			item.SelectedIP = ""
			item.Route = "expired_system_dns"
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Host < items[j].Host })
	return items
}

func (g *googleNetwork) remember(host string) {
	if !g.enabled || !googleDownloadHost(host) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.hosts[host]; exists {
		return
	}
	if len(g.hosts) >= 8 {
		// Bound memory without permanently excluding newly encountered CDN hosts.
		for key, state := range g.hosts {
			if !state.Probing && (state.ExpiresAt == nil || !time.Now().Before(*state.ExpiresAt)) && !time.Now().Before(state.RetryAt) {
				delete(g.hosts, key)
				break
			}
		}
	}
	if len(g.hosts) < 8 {
		g.hosts[host] = googleHostStatus{Host: host, Route: "system_dns", Candidates: []googleProbeResult{}}
	}
}

func (g *googleNetwork) refresh(parent context.Context, host string) error {
	if !googleDownloadHost(host) {
		return errGoogleHost
	}
	if !g.enabled {
		return errGoogleDisabled
	}
	g.remember(host)
	now := time.Now().UTC()
	g.mu.Lock()
	state, exists := g.hosts[host]
	if !exists || state.Probing || now.Before(state.RetryAt) {
		g.mu.Unlock()
		return errGoogleCooldown
	}
	state.Probing = true
	state.RetryAt = now.Add(googleProbeInterval)
	g.hosts[host] = state
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+host+"/", nil)
	proxy, proxyErr := g.proxy(request)
	route := "probe_failed_system_dns"
	results := []googleProbeResult{}
	selected := ""
	var expires *time.Time
	var probeErr error = errGoogleProbe
	if proxyErr == nil && proxy != nil {
		route = "proxy_managed"
		probeErr = nil
	} else if proxyErr == nil {
		candidates, err := g.lookup(ctx, host)
		resolvedAt := time.Now().UTC()
		if err == nil {
			// Probe at most eight DNS candidates, with only two simultaneous connections.
			seen := make(map[netip.Addr]bool)
			unique := make([]googleCandidate, 0, 8)
			for _, c := range candidates {
				c.IP = c.IP.Unmap()
				if len(unique) == 8 {
					break
				}
				if !googlePublicIP(c.IP) || seen[c.IP] || c.TTL <= 0 {
					continue
				}
				seen[c.IP] = true
				c.TTL = min(c.TTL, 5*time.Minute)
				unique = append(unique, c)
			}
			results = make([]googleProbeResult, len(unique))
			var workers sync.WaitGroup
			for i, c := range unique {
				workers.Add(1)
				go func(i int, c googleCandidate) {
					defer workers.Done()
					results[i].IP = c.IP.String()
					select {
					case g.probeSlots <- struct{}{}:
					case <-ctx.Done():
						return
					}
					defer func() { <-g.probeSlots }()
					probeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
					defer stop()
					latency, err := g.probe(probeCtx, host, c.IP)
					if err == nil && probeCtx.Err() == nil {
						results[i].Success = true
						results[i].TLSConnectMS = float64(latency) / float64(time.Millisecond)
					}
				}(i, c)
			}
			workers.Wait()
			best := -1
			for i, result := range results {
				if result.Success && time.Now().Before(resolvedAt.Add(unique[i].TTL)) &&
					(best < 0 || result.TLSConnectMS < results[best].TLSConnectMS) {
					best = i
				}
			}
			// Avoid switching on a few milliseconds of probe noise. The current IP
			// must still appear in fresh DNS answers and pass a new verified probe.
			if best >= 0 {
				for i, result := range results {
					if result.IP == state.SelectedIP && result.Success && time.Now().Before(resolvedAt.Add(unique[i].TTL)) &&
						result.TLSConnectMS <= results[best].TLSConnectMS*1.2+5 {
						best = i
						break
					}
				}
			}
			if best >= 0 && ctx.Err() == nil {
				selected = results[best].IP
				value := resolvedAt.Add(unique[best].TTL)
				expires = &value
				route = "optimized_tls"
				probeErr = nil
			}
		}
	}
	g.mu.Lock()
	previous := g.hosts[host].SelectedIP
	g.hosts[host] = googleHostStatus{Host: host, Route: route, SelectedIP: selected, CheckedAt: &now,
		ExpiresAt: expires, RetryAt: now.Add(googleProbeInterval), Candidates: results}
	g.mu.Unlock()
	if previous != selected {
		g.transport.CloseIdleConnections()
	}
	return probeErr
}

func (g *googleNetwork) refreshKnown(ctx context.Context) error {
	for _, state := range g.status() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = g.refresh(ctx, state.Host)
	}
	return nil
}

func (g *googleNetwork) connectTLS(ctx context.Context, host, address string) (net.Conn, error) {
	conn, err := g.dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	config := g.tlsConfig.Clone()
	config.ServerName = host
	secure := tls.Client(conn, config)
	if err := secure.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return secure, nil
}

func (g *googleNetwork) dialTLS(parent context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errGoogleHost
	}
	g.mu.RLock()
	state := g.hosts[host]
	g.mu.RUnlock()
	if g.enabled && googleDownloadHost(host) && state.SelectedIP != "" && state.ExpiresAt != nil && time.Now().Before(*state.ExpiresAt) {
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		conn, err := g.connectTLS(attempt, host, net.JoinHostPort(state.SelectedIP, port))
		stop()
		if err == nil {
			return conn, nil
		}
		g.mu.Lock()
		current := g.hosts[host]
		if current.SelectedIP == state.SelectedIP {
			current.SelectedIP = ""
			current.Route = "connection_failed_system_dns"
			g.hosts[host] = current
		}
		g.mu.Unlock()
	}
	return g.connectTLS(ctx, host, address)
}

type googleDownloadTransport struct{ network *googleNetwork }

func googleDownloadURL(value *url.URL) bool {
	return value != nil && value.Scheme == "https" && value.Opaque == "" && value.User == nil &&
		(value.Port() == "" || value.Port() == "443") &&
		(googleDownloadHost(value.Hostname()) || value.Hostname() == "www.googleapis.com")
}

func (t googleDownloadTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !googleDownloadURL(r.URL) || (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
		(r.Host != "" && r.Host != r.URL.Host) {
		return nil, errGoogleHost
	}
	t.network.remember(r.URL.Hostname())
	return t.network.transport.RoundTrip(r)
}

// For the Drive download adapter. OAuth token refresh uses a separate client.
// Changing only the dial address preserves the original Host and verified TLS SNI.
func (g *googleNetwork) downloadClient() *http.Client {
	return &http.Client{Transport: googleDownloadTransport{g}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !googleDownloadURL(r.URL) {
			return errGoogleHost
		}
		r.Header.Del("Referer")
		// net/http can copy the original sensitive headers again on later hops.
		// Once a redirect crosses hosts, keep credentials stripped for the chain.
		for _, previous := range via {
			if r.URL.Host != previous.URL.Host {
				r.Header.Del("Authorization")
				r.Header.Del("Cookie")
				r.Header.Del("Proxy-Authorization")
				break
			}
		}
		return nil
	}}
}

type googleDNSResponse struct {
	Status   int
	TC       bool
	Question []struct {
		Name string
		Type int
	}
	Answer []struct {
		Name string
		Type int
		TTL  int64
		Data string
	}
}

func parseGoogleDNS(data []byte, host string, qtype int) ([]googleCandidate, error) {
	var reply googleDNSResponse
	if json.Unmarshal(data, &reply) != nil || reply.Status != 0 || reply.TC || len(reply.Question) != 1 ||
		strings.TrimSuffix(strings.ToLower(reply.Question[0].Name), ".") != host || reply.Question[0].Type != qtype {
		return nil, errGoogleProbe
	}
	names := map[string]bool{host: true}
	ttl := int64(300)
	for range 8 {
		changed := false
		for _, record := range reply.Answer {
			name := strings.TrimSuffix(strings.ToLower(record.Name), ".")
			if record.Type == 5 && names[name] {
				target := strings.TrimSuffix(strings.ToLower(record.Data), ".")
				if !names[target] {
					names[target] = true
					changed = true
				}
				ttl = min(ttl, record.TTL)
			}
		}
		if !changed {
			break
		}
	}
	candidates := []googleCandidate{}
	for _, record := range reply.Answer {
		if record.Type != qtype || !names[strings.TrimSuffix(strings.ToLower(record.Name), ".")] {
			continue
		}
		ip, err := netip.ParseAddr(record.Data)
		if err == nil && googlePublicIP(ip) && ((qtype == 1 && ip.Is4()) || (qtype == 28 && ip.Is6())) {
			candidates = append(candidates, googleCandidate{IP: ip, TTL: time.Duration(min(ttl, record.TTL)) * time.Second})
		}
	}
	return candidates, nil
}

func (g *googleNetwork) resolveDoH(parent context.Context, host string) ([]googleCandidate, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	started := time.Now()
	candidates := []googleCandidate{}
	for _, query := range []struct {
		name string
		kind int
	}{{"A", 1}, {"AAAA", 28}} {
		endpoint := "https://dns.google/resolve?" + url.Values{"name": {host}, "type": {query.name}, "edns_client_subnet": {"0.0.0.0/0"}}.Encode()
		request, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		request.Header.Set("Accept", "application/dns-json")
		response, err := g.dnsClient.Do(request)
		if err != nil {
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, 65537))
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK || readErr != nil || len(data) > 65536 {
			continue
		}
		if items, err := parseGoogleDNS(data, host, query.kind); err == nil {
			candidates = append(candidates, items...)
		}
	}
	if len(candidates) == 0 {
		return nil, errGoogleProbe
	}
	for i := range candidates {
		candidates[i].TTL -= time.Since(started)
	}
	return candidates, nil
}
