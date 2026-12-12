package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"testing"
	"time"

	tsclient "tailscale.com/client/tailscale"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

type tailnetFixture struct {
	self, remote netip.Addr
	status       *ipnstate.Status
	identity     tailcfg.StableNodeID
	dials        []string
	ping         map[string]any
}

func newTailnetFixture() *tailnetFixture {
	f := &tailnetFixture{self: netip.MustParseAddr("100.64.1.1"), remote: netip.MustParseAddr("100.64.1.2"), identity: "node-b"}
	f.status = &ipnstate.Status{
		BackendState: "Running", TailscaleIPs: []netip.Addr{f.self},
		Self: &ipnstate.PeerStatus{ID: "node-a", DNSName: "self.example.ts.net.", TailscaleIPs: []netip.Addr{f.self}},
		Peer: map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): {
			ID: "node-b", InNetworkMap: true, DNSName: "relay.example.ts.net.", TailscaleIPs: []netip.Addr{f.remote},
		}},
	}
	return f
}

func (f *tailnetFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	var value any
	switch req.URL.Path {
	case "/localapi/v0/status":
		value = f.status
	case "/localapi/v0/whois":
		value = apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: f.identity, Addresses: []netip.Prefix{netip.PrefixFrom(f.remote, 32)}}}
	case "/localapi/v0/ping":
		value = f.ping
	case "/localapi/v0/dial":
		f.dials = append(f.dials, net.JoinHostPort(req.Header.Get("Dial-Host"), req.Header.Get("Dial-Port")))
		tunnel, peer := net.Pipe()
		go func() { defer peer.Close(); io.Copy(peer, peer) }()
		httptrace.ContextClientTrace(req.Context()).GotConn(httptrace.GotConnInfo{Conn: tunnel})
		return &http.Response{StatusCode: http.StatusSwitchingProtocols, Header: make(http.Header), Body: tunnel}, nil
	default:
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(raw))}, nil
}

func TestPrivateDialResolvesOnlyCurrentNodeIPs(t *testing.T) {
	f := newTailnetFixture()
	client := &tsclient.LocalClient{Transport: f, OmitAuth: true}
	for _, address := range []string{"public.example:443", "unknown.example.ts.net:80", "100.64.1.130:80", "127.0.0.1:80", "relay.example.ts.net:0"} {
		if conn, _, err := dialTailnet(context.Background(), client, "tcp", address); err == nil {
			conn.Close()
			t.Fatalf("accepted %s", address)
		}
	}
	if len(f.dials) != 0 {
		t.Fatal("unverified destination was dialed")
	}
	for _, address := range []string{"ReLaY.Example.ts.net.:443", "100.64.1.2:443"} {
		conn, ip, err := dialTailnet(context.Background(), client, "tcp", address)
		if err != nil || ip != f.remote {
			t.Fatalf("verified dial failed: %v", err)
		}
		conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := conn.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, 2)
		if _, err := io.ReadFull(conn, data); err != nil || string(data) != "ok" {
			t.Fatal("tunnel read failed", err)
		}
		conn.Close()
	}
	for _, address := range f.dials {
		if address != "100.64.1.2:443" {
			t.Fatalf("un-pinned address %s", address)
		}
	}
	f.identity = "changed"
	if conn, _, err := dialTailnet(context.Background(), client, "tcp", "relay.example.ts.net:443"); err == nil {
		conn.Close()
		t.Fatal("node changed during dial")
	}
}

func TestPrivateIngressRequiresOwnListenerAndVerifiedRemote(t *testing.T) {
	f := newTailnetFixture()
	client := &tsclient.LocalClient{Transport: f, OmitAuth: true}
	ctx := context.Background()
	tcp := func(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 11459} }
	if err := verifyTailnetIngress(ctx, client, "100.64.1.2:1234", tcp("100.64.1.1")); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range [][2]string{{"127.0.0.1:1234", "100.64.1.1"}, {"100.64.1.2:1234", "127.0.0.1"}, {"100.64.1.2:1234", "100.64.1.13"}, {"100.64.1.12:1234", "100.64.1.1"}} {
		if err := verifyTailnetIngress(ctx, client, endpoint[0], tcp(endpoint[1])); err == nil {
			t.Fatalf("accepted ineligible endpoints %v", endpoint)
		}
	}
	f.status.BackendState = "Stopped"
	if err := verifyTailnetIngress(ctx, client, "100.64.1.2:1234", tcp("100.64.1.1")); err == nil {
		t.Fatal("accepted stopped daemon")
	}
}

func TestTailnetCheckObservesTCPBeforeReportingPath(t *testing.T) {
	f := newTailnetFixture()
	client := &tsclient.LocalClient{Transport: f, OmitAuth: true}
	for _, row := range []struct {
		ping map[string]any
		path string
	}{
		{map[string]any{"DERPRegionID": 1}, "derp"}, {map[string]any{"Endpoint": "1.2.3.4:1234"}, "direct"},
		{map[string]any{"PeerRelay": "relay"}, "peer-relay"}, {map[string]any{"Err": "failed"}, "unknown"},
	} {
		f.ping = row.ping
		check := probeTailnetEndpoint(context.Background(), client, "https://relay.example.ts.net/peer/gpu/v1")
		if !check.Reachable || check.Path != row.path {
			t.Fatalf("unexpected check: %+v", check)
		}
	}
	check := probeTailnetEndpoint(context.Background(), client, "https://another.example.ts.net/v1")
	if check.Reachable || len(f.dials) != 4 {
		t.Fatal("unconfigured node was probed")
	}
}
