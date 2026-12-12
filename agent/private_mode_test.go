package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func unexpectedTransport(t *testing.T) transportFunc {
	t.Helper()
	return func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected network call to %s", r.URL)
		return nil, errors.New("unexpected route")
	}
}
func TestPrivateOnlyBlocksPublicDiscoveryAndProviderCalls(t *testing.T) {
	a := testAgent(t)
	a.cfg.PrivateOnly = true
	gpu := gpu("local")
	other := gpu
	other.ID = "external"
	other.BaseURL = "https://outside.example/v1"
	other.Model = "private-test/public"
	paid := other
	paid.ID = "paid"
	paid.Kind = "openrouter"
	paid.BaseURL = "https://openrouter.ai/api/v1"
	paid.KeyEnv = "PAID_TEST_KEY"
	paid.MonthlyUSD = 1
	paid.RPM = 2
	a.cfg.Resources = []Resource{paid, other, gpu}
	a.cfg.Pools = []Pool{{Name: "mixed", Members: []string{"paid", "external", "local"}}}
	a.client.Transport = unexpectedTransport(t)
	a.jsonClient.Transport = unexpectedTransport(t)
	catalogs := 0
	a.privateJSONClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != gpu.BaseURL+"/models" {
			t.Fatalf("nonlocal probe: %s", req.URL)
		}
		catalogs++
		return respond(200, `{"data":[{"id":"actual-local"}]}`), nil
	})
	a.syncOnce()
	if catalogs != 1 {
		t.Fatalf("wrong private probe count: %d", catalogs)
	}
	a.privateClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != gpu.BaseURL+"/chat/completions" {
			t.Fatalf("private dispatch to %s", req.URL)
		}
		return respond(200, "{}"), nil
	})
	if w := localCall(a, "POST", "/v1/chat/completions", chatWith("mixed"), ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := localCall(a, "POST", "/v1/chat/completions", chatWith(paid.Model), ""); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := localCall(a, "POST", "/admin/models", `{"base_url":"https://outside.example/v1"}`, a.admin); w.Code != 400 {
		t.Fatal("public catalog accepted")
	}
	w := localCall(a, "GET", "/v1/models", "", "")
	if strings.Contains(w.Body.String(), paid.Model) {
		t.Fatalf("public model offered: %s", w.Body.String())
	}
	t.Setenv("RELAYPOOL_HOME", a.dir)
	if err := saveData(a.dir, "config.json", a.cfg); err != nil {
		t.Fatal(err)
	}
	if err := discoverCommand([]string{"--url", paid.BaseURL}); !errors.Is(err, errPrivateTarget) {
		t.Fatalf("standalone discovery did not enforce mode: %v", err)
	}
}

func TestPrivatePeerHandoffToNormalContributor(t *testing.T) {
	host := contributor(t)
	host.cfg.AdvertiseURL = "https://desk.example.ts.net"
	host.client.Transport = unexpectedTransport(t)
	calls := 0
	host.privateClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != host.cfg.Resources[0].BaseURL+"/chat/completions" || bearer(r) != "" {
			t.Fatalf("invalid final hop %s", r.URL)
		}
		return respond(200, `{"choices":[]}`), nil
	})

	a := testAgent(t)
	a.cfg.PrivateOnly = true
	a.cfg.ControlURL = "https://control.test"
	a.ident = Identity{a.cfg.ControlURL, "viewer"}
	resource := Peer{ID: "a", Name: "desk", Kind: "llama", BaseURL: host.cfg.AdvertiseURL + "/peer/a/v1", Model: "actual-a", Online: true, Token: "ticket", PrivatePeer: true}
	legacy := resource
	legacy.ID = "old"
	legacy.BaseURL = "https://old.example.ts.net/peer/old/v1"
	legacy.PrivatePeer = false
	public := resource
	public.ID = "web"
	public.BaseURL = "https://outside.example/peer/web/v1"
	snapshot := Snapshot{Team: Team{ID: "team"}, Resources: []Peer{legacy, public, resource}}
	a.snap = snapshot
	a.seen = time.Now()
	a.cfg.Pools = []Pool{{Name: "ordered", Members: []string{"old", "web", "a"}}}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/snapshot" {
			t.Fatal(r.URL)
		}
		b, _ := json.Marshal(snapshot)
		return respond(200, string(b)), nil
	})
	a.client.Transport = unexpectedTransport(t)
	a.privateClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != resource.BaseURL+"/private/chat/completions" || bearer(req) != "ticket" {
			t.Fatalf("private protocol missing %s", req.URL)
		}
		// Tailscale Serve may proxy to the normal-mode contributor on loopback.
		// Its private protocol still forces the ultimate backend to be private.
		forwarded := httptest.NewRecorder()
		host.peerHTTP(forwarded, req)
		return forwarded.Result(), nil
	})
	w := localCall(a, "POST", "/v1/chat/completions", chatWith("ordered"), "")
	if w.Code != 200 || calls != 1 {
		t.Fatalf("private relay failed %d %s", w.Code, w.Body.String())
	}
	host.cfg.Resources[0].BaseURL = "https://public-backend.example/v1"
	w = localCall(a, "POST", "/v1/chat/completions", chatWith("ordered"), "")
	if w.Code != 503 || calls != 1 {
		t.Fatal("relay accepted public ultimate backend", w.Code, w.Body.String())
	}
	host.cfg.Resources[0].Kind = "openrouter"
	host.cfg.Resources[0].BaseURL = "https://openrouter.ai/api/v1"
	w = localCall(a, "POST", "/v1/chat/completions", chatWith("ordered"), "")
	if w.Code != 503 || calls != 1 {
		t.Fatal("relay accepted paid ultimate backend", w.Code, w.Body.String())
	}
}

func TestPrivateOnlyHostRejectsUnattributedIngress(t *testing.T) {
	host := contributor(t)
	host.cfg.PrivateOnly = true
	host.client.Transport = unexpectedTransport(t)
	host.privateClient.Transport = unexpectedTransport(t)
	for _, path := range []string{"/peer/a/v1/chat/completions", "/peer/a/v1/private/chat/completions"} {
		req := httptest.NewRequest("POST", "http://contributor"+path, strings.NewReader(chatWith("actual-a")))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer ticket")
		req.Header.Set("X-Forwarded-For", "100.64.0.99")
		w := httptest.NewRecorder()
		host.peerHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("accepted unverified ingress: %d %s", w.Code, w.Body.String())
		}
	}
}
func TestPrivateRetryNeverDowngrades(t *testing.T) {
	a := testAgent(t)
	a.cfg.PrivateOnly = true
	setPool(a, "ordered")
	hidden := gpu("public")
	hidden.BaseURL = "https://public.example/v1"
	a.cfg.Resources = append(a.cfg.Resources, hidden)
	a.cfg.Pools[0].Members = []string{"a", "public", "b"}
	a.client.Transport = unexpectedTransport(t)
	n := 0
	a.privateClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		n++
		switch req.URL.Path {
		case "/a/v1/chat/completions":
			a.mu.Lock()
			a.cfg.PrivateOnly = false
			a.mu.Unlock()
			return respond(503, "busy"), nil
		case "/b/v1/chat/completions":
			return respond(200, "{}"), nil
		default:
			t.Fatal("private route downgraded", req.URL)
			return nil, nil
		}
	})
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	if w.Code != 200 || n != 2 {
		t.Fatal(w.Code, n, w.Body.String())
	}
}
func TestPrivateTargetClassificationAndLegacyConfig(t *testing.T) {
	for _, v := range []struct {
		url         string
		local, peer bool
	}{{"http://localhost:8080/v1", true, false}, {"http://[::1]:8080/v1", true, false}, {"https://host.tailnet.ts.net/v1", true, true}, {"http://100.96.0.3:8080/v1", true, true}, {"https://example.com/v1", false, false}, {"https://host.ts.net.example.org/v1", false, false}, {"http://192.168.1.100/v1", false, false}} {
		if privateTargetURL(v.url, true) != v.local || privateTargetURL(v.url, false) != v.peer {
			t.Fatal(v.url)
		}
	}
	var c Config
	if err := json.Unmarshal([]byte(`{"device_name":"existing"}`), &c); err != nil || c.PrivateOnly {
		t.Fatal("legacy mode changed", err)
	}
	a := testAgent(t)
	a.cfg.Contribute = true
	a.cfg.AdvertiseURL = "https://relay.ours.ts.net"
	local := gpu("a")
	public := gpu("b")
	public.BaseURL = "https://gpu.example/v1"
	paid := gpu("or")
	paid.Kind = "openrouter"
	a.cfg.Resources = []Resource{local, public, paid}
	a.cfg.PrivateOnly = true
	for _, r := range a.cfg.Resources {
		a.health[r.ID] = true
	}
	adv := a.heartbeatLocked(true)
	if !adv.Configured[0].PrivatePeer || adv.Configured[1].PrivatePeer || adv.Configured[2].PrivatePeer {
		t.Fatal("unsafe private capability advertisement")
	}
	if len(adv.Resources) != 1 || adv.Resources[0].ID != local.ID {
		t.Fatal("stale health exposed public routes in private mode")
	}
	a.cfg.AdvertiseURL = "https://relay.example.org"
	adv = a.heartbeatLocked(true)
	if len(adv.Resources) != 0 || len(adv.Configured) != 3 {
		t.Fatal("private host advertised a public ingress or dropped configured resources")
	}
	if p := a.status()["resources"].([]Peer); !p[0].PrivateEligible || p[1].PrivateEligible || p[2].PrivateEligible {
		t.Fatal("incorrect route eligibility")
	}
}
