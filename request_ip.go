package main

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

func parseTrustedProxies(value string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0)
	if strings.TrimSpace(value) == "" {
		return prefixes, nil
	}
	if len(value) > 4096 {
		return nil, errors.New("trusted proxy configuration is too long")
	}
	for _, item := range strings.Split(value, ",") {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(item))
		if err != nil {
			return nil, errors.New("trusted proxies must be explicit CIDR ranges")
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func (api *mediaAPI) trustedProxy(address netip.Addr) bool {
	for _, prefix := range api.trustedProxies {
		if prefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

func (api *mediaAPI) requestAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !api.trustedProxy(peer) {
		return r.RemoteAddr
	}
	header := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if header == "" || len(header) > 2048 {
		return r.RemoteAddr
	}
	parts := strings.Split(header, ",")
	if len(parts) > 16 {
		return r.RemoteAddr
	}
	chain := make([]netip.Addr, 0, len(parts))
	for _, part := range parts {
		address, err := netip.ParseAddr(strings.TrimSpace(part))
		if err != nil {
			return r.RemoteAddr
		}
		chain = append(chain, address.Unmap())
	}
	// Walk from the known peer toward the client and stop at the first
	// untrusted hop. Client-supplied prefixes cannot override that boundary.
	address := peer.Unmap()
	for index := len(chain) - 1; index >= 0 && api.trustedProxy(address); index-- {
		address = chain[index]
	}
	return net.JoinHostPort(address.String(), "0")
}
