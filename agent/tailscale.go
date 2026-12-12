package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	tsclient "tailscale.com/client/tailscale"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

// Use the installed daemon's existing identity. LocalClient handles both macOS
// Network Extension variants and the Linux tailscaled Unix socket.
var localTailscale tsclient.LocalClient

type TailnetCheck struct {
	Reachable bool   `json:"reachable"`
	Path      string `json:"path"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail"`
}

func tailnetStatus(ctx context.Context, client *tsclient.LocalClient) (*ipnstate.Status, error) {
	status, err := client.Status(ctx)
	if err != nil || status == nil {
		if runtime.GOOS == "linux" {
			release, _ := os.ReadFile("/proc/sys/kernel/osrelease")
			if strings.Contains(strings.ToLower(string(release)), "microsoft") {
				return nil, errors.New("start Tailscale inside WSL to verify private connections; the Windows daemon is outside this Linux instance")
			}
		}
		return nil, errors.New("cannot reach the local Tailscale daemon; open or start Tailscale on this device")
	}
	if status.BackendState != "Running" || status.Self == nil || len(status.TailscaleIPs) == 0 {
		return nil, errors.New("Tailscale is not connected; sign in and connect this device")
	}
	return status, nil
}

// Match only node addresses from the current authenticated netmap. AllowedIPs
// includes subnet and exit routes, which are intentionally ineligible.
func tailnetNode(status *ipnstate.Status, host, network string) (tailcfg.StableNodeID, []netip.Addr, error) {
	host = strings.TrimSuffix(host, ".")
	input, parseErr := netip.ParseAddr(host)
	if !tailscale(host) {
		return "", nil, errors.New("use a Tailscale node IP or full MagicDNS name for a private connection")
	}
	var id tailcfg.StableNodeID
	var candidates []netip.Addr
	match := func(node *ipnstate.PeerStatus) bool {
		if node == nil || node.ID == "" || node.Expired {
			return true
		}
		matchesName := parseErr != nil && strings.EqualFold(host, strings.TrimSuffix(node.DNSName, "."))
		for _, ip := range node.TailscaleIPs {
			if (!matchesName && ip != input) || !tsaddr.IsTailscaleIP(ip) || (network == "tcp4" && !ip.Is4()) || (network == "tcp6" && !ip.Is6()) {
				continue
			}
			if id != "" && id != node.ID {
				return false
			}
			id = node.ID
			candidates = append(candidates, ip)
		}
		return true
	}
	match(status.Self)
	for _, peer := range status.Peer {
		if peer != nil && peer.InNetworkMap && !match(peer) {
			return "", nil, errors.New("the Tailscale endpoint has an ambiguous node identity")
		}
	}
	if len(candidates) == 0 {
		return "", nil, errors.New("the configured endpoint is not a node in this device’s current Tailscale network")
	}
	return id, candidates, nil
}

func privateDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, _, err := dialTailnet(ctx, &localTailscale, network, address)
	return conn, err
}

func dialTailnet(ctx context.Context, client *tsclient.LocalClient, network, address string) (net.Conn, netip.Addr, error) {
	var zero netip.Addr
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, zero, errors.New("a private relay requires TCP")
	}
	host, portText, err := net.SplitHostPort(address)
	port, portErr := strconv.ParseUint(portText, 10, 16)
	if err != nil || portErr != nil || port == 0 || !tailscale(strings.TrimSuffix(host, ".")) {
		return nil, zero, errors.New("a private relay requires a Tailscale node address and TCP port")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := tailnetStatus(ctx, client)
	if err != nil {
		return nil, zero, err
	}
	id, candidates, err := tailnetNode(status, host, network)
	if err != nil {
		return nil, zero, err
	}
	for _, ip := range candidates {
		// Dial the verified literal through the daemon. Never pass the name
		// to the system resolver and never fall back to a regular TCP dial.
		conn, err := client.DialTCP(ctx, ip.String(), uint16(port))
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		if err := confirmTailnetIdentity(ctx, client, ip.String(), ip, id); err != nil {
			conn.Close()
			return nil, zero, err
		}
		return conn, ip, nil
	}
	return nil, zero, errors.New("Tailscale could not connect to the configured port; check the service, listener and tailnet access rules")
}

func confirmTailnetIdentity(ctx context.Context, client *tsclient.LocalClient, address string, ip netip.Addr, id tailcfg.StableNodeID) error {
	who, err := client.WhoIs(ctx, address)
	if err == nil && who != nil && who.Node != nil && who.Node.StableID == id {
		for _, assigned := range who.Node.Addresses {
			if assigned.Addr() == ip && assigned.Bits() == ip.BitLen() {
				return nil
			}
		}
	}
	return errors.New("the local Tailscale daemon could not confirm the node identity")
}

func verifyPrivatePeer(ctx context.Context, remoteAddr string, localAddr net.Addr) error {
	return verifyTailnetIngress(ctx, &localTailscale, remoteAddr, localAddr)
}

func verifyTailnetIngress(ctx context.Context, client *tsclient.LocalClient, remoteAddr string, localAddr net.Addr) error {
	remote, err := netip.ParseAddrPort(remoteAddr)
	local, ok := localAddr.(*net.TCPAddr)
	if err != nil || !ok || local == nil || !tsaddr.IsTailscaleIP(remote.Addr().Unmap()) {
		return errors.New("private requests require a direct connection from a Tailscale node")
	}
	localIP := local.AddrPort().Addr().Unmap()
	if !tsaddr.IsTailscaleIP(localIP) {
		return errors.New("private requests must arrive on this device’s Tailscale address")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	status, err := tailnetStatus(ctx, client)
	if err != nil {
		return err
	}
	if !slices.Contains(status.TailscaleIPs, localIP) {
		return errors.New("the listener address is not assigned to this Tailscale device")
	}
	ip := remote.Addr().Unmap()
	id, _, err := tailnetNode(status, ip.String(), "tcp")
	if err != nil {
		return err
	}
	return confirmTailnetIdentity(ctx, client, netip.AddrPortFrom(ip, remote.Port()).String(), ip, id)
}

// The admin handler supplies the stored relay URL for a selected resource.
func checkTailnetEndpoint(ctx context.Context, baseURL string) TailnetCheck {
	return probeTailnetEndpoint(ctx, &localTailscale, baseURL)
}

func probeTailnetEndpoint(ctx context.Context, client *tsclient.LocalClient, baseURL string) TailnetCheck {
	result := TailnetCheck{Path: "unknown"}
	u, err := cleanURL(baseURL)
	if err != nil {
		result.Detail = "Invalid configured relay URL"
		return result
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	start := time.Now()
	conn, ip, err := dialTailnet(ctx, client, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		result.Detail = err.Error()
		return result
	}
	result.Reachable = true
	result.LatencyMS = time.Since(start).Milliseconds()
	conn.Close()
	result.Detail = "The configured TCP port accepted a connection through Tailscale."
	// Path information is an optional DISCO ping to this same verified node.
	// The peer may accept TCP while declining pings.
	pingCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	args := url.Values{"ip": {ip.String()}, "type": {string(tailcfg.PingDisco)}}
	req, err := http.NewRequestWithContext(pingCtx, http.MethodPost, "http://"+apitype.LocalAPIHost+"/localapi/v0/ping?"+args.Encode(), nil)
	if err != nil {
		return result
	}
	res, err := client.DoLocalRequest(req)
	if err != nil {
		return result
	}
	defer res.Body.Close()
	var ping struct {
		Err, Endpoint, PeerRelay string
		DERPRegionID             int
	}
	if res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&ping) == nil && ping.Err == "" {
		switch {
		case ping.PeerRelay != "":
			result.Path = "peer-relay"
		case ping.DERPRegionID > 0:
			result.Path = "derp"
		case ping.Endpoint != "":
			result.Path = "direct"
		}
	}
	return result
}
