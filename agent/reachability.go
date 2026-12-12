package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"time"
)

type reachabilityReport struct {
	Reachable bool      `json:"reachable"`
	Transport string    `json:"transport"`
	Path      string    `json:"path,omitempty"`
	LatencyMS int64     `json:"latency_ms,omitempty"`
	Detail    string    `json:"detail"`
	CheckedAt time.Time `json:"checked_at"`
}

func (a *Agent) checkResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"resource_id"`
	}
	if err := decode(w, r, &req); err != nil || strings.TrimSpace(req.ID) == "" || len(req.ID) > 256 {
		reject(w, 400, "resource ID or display name required")
		return
	}
	a.mu.RLock()
	private := a.cfg.PrivateOnly
	var match Peer
	matches := 0
	// Local entries take precedence over the same resource in our team snapshot.
	for _, p := range a.peersLocked() {
		if p.ID == req.ID {
			match = p
			matches = 1
			break
		}
		if strings.EqualFold(p.Name, req.ID) {
			match = p
			matches++
		}
	}
	base := match.BaseURL
	if match.Local {
		for _, b := range a.cfg.Resources {
			if b.ID == match.ID {
				base = b.BaseURL
				break
			}
		}
	}
	a.mu.RUnlock()
	if matches > 1 {
		reject(w, 409, "multiple resources have that name; use an ID from relaypool status")
		return
	}
	if matches == 0 || base == "" {
		reject(w, 404, "resource not found on this device or team")
		return
	}
	kind, remote, privatePeer := match.Kind, !match.Local, match.PrivatePeer
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	result := probeResource(ctx, base, kind, private, remote, privatePeer)
	result.CheckedAt = time.Now().UTC()
	send(w, 200, result)
}

func probeResource(ctx context.Context, base, kind string, private, remote, privatePeer bool) reachabilityReport {
	result := reachabilityReport{Transport: "Unavailable"}
	u, err := cleanURL(base)
	if err != nil || permittedURL(base, true) != nil {
		result.Detail = "Invalid resource address."
		return result
	}
	host := u.Hostname()
	if private && (kind == "openrouter" || !privateTargetURL(base, !remote) || (remote && !privatePeer)) {
		result.Detail = "This route is excluded by private inference."
		return result
	}
	if tailscale(host) {
		check := checkTailnetEndpoint(ctx, base)
		return reachabilityReport{Reachable: check.Reachable, Transport: "Tailscale", Path: check.Path, LatencyMS: check.LatencyMS, Detail: check.Detail}
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	dialHost := host
	if strings.EqualFold(host, "localhost") {
		dialHost = "127.0.0.1"
	}
	target := net.JoinHostPort(dialHost, port)
	result.Transport = "HTTPS"
	if loopback(host) {
		result.Transport = "Loopback"
	}
	start := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
	if err != nil {
		result.Detail = "Could not connect to the configured host and port."
		return result
	}
	defer conn.Close()
	if u.Scheme == "https" {
		secured := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := secured.HandshakeContext(ctx); err != nil {
			result.Detail = "The endpoint did not complete a trusted TLS handshake."
			return result
		}
	}
	result.Reachable = true
	result.LatencyMS = time.Since(start).Milliseconds()
	result.Detail = "Connected to the configured endpoint. Model readiness and credentials are checked separately."
	return result
}
