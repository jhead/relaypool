package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

var errPrivateTarget = errors.New("private-only inference requires a loopback or verified Tailscale endpoint")

// This is an eligibility check. The transport establishes the actual Tailscale
// identity before sending a request to a non-loopback destination.
func privateTargetURL(raw string, allowLoopback bool) bool {
	u, e := cleanURL(raw)
	if e != nil {
		return false
	}
	return allowLoopback && loopback(u.Hostname()) || tailscale(u.Hostname())
}
func (r Resource) privateEligible() bool {
	return (r.Kind == "llama" || r.Kind == "openai") && privateTargetURL(r.BaseURL, true)
}
func (p Peer) privateRelayEligible() bool {
	return (p.Kind == "llama" || p.Kind == "openai") && p.PrivatePeer && privateTargetURL(p.BaseURL, false)
}
func (a *Agent) privateOnly() bool { a.mu.RLock(); defer a.mu.RUnlock(); return a.cfg.PrivateOnly }

func privateTransport(base *http.Transport) *http.Transport {
	t := base.Clone()
	t.Proxy = nil
	// Recheck membership on each new request, including health probes.
	t.DisableKeepAlives = true
	t.ForceAttemptHTTP2 = false
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	t.TLSClientConfig.NextProtos = []string{"http/1.1"}
	t.DialTLSContext = nil
	t.DialTLS = nil
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if loopback(host) {
			// Keep localhost local without consulting a DNS resolver.
			if strings.EqualFold(host, "localhost") {
				host = "127.0.0.1"
			}
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(host, port))
		}
		if !tailscale(host) {
			return nil, &net.OpError{Op: "dial", Net: network, Err: errPrivateTarget}
		}
		conn, err := privateDialContext(ctx, network, address)
		if err != nil {
			return nil, &net.OpError{Op: "dial", Net: network, Err: err}
		}
		return conn, nil
	}
	return t
}

func (a *Agent) discoverModels(ctx context.Context, req discoveryRequest) (modelCatalog, error) {
	client := a.jsonClient
	if a.privateOnly() {
		if !privateTargetURL(req.BaseURL, true) {
			return modelCatalog{}, errPrivateTarget
		}
		client = a.privateJSONClient
	}
	return discoverBackend(ctx, client, req)
}
