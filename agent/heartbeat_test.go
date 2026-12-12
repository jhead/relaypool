package main

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Exercise the same two-list handoff used by real contributors and consumers,
// including the last configuration of a relay that stops without another beat.
func TestConfiguredRelayInventory(t *testing.T) {
	host := testAgent(t)
	gpu := gpu("desk")
	gpu.Models = []string{gpu.Model, "unloaded"}
	paid := Resource{ID: "paid", Name: "OpenRouter", Kind: "openrouter", Model: "org/one", Models: []string{"org/one", "org/two"}, BaseURL: "https://openrouter.ai/api/v1", KeyEnv: "PRIVATE_BACKEND_KEY", MaxConcurrent: 2}
	t.Setenv(paid.KeyEnv, "provider-secret")
	host.cfg.Resources = []Resource{gpu, paid}
	host.cfg.Contribute = true
	host.cfg.ControlURL = "https://control.test"
	host.cfg.AdvertiseURL = "https://my-relay.test"
	host.ident = Identity{host.cfg.ControlURL, "device-token"}
	host.health[gpu.ID] = true
	host.availableModels = map[string][]string{gpu.ID: {gpu.Model}, paid.ID: {}}
	var beat heartbeatBody
	host.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/heartbeat" || bearer(req) != "device-token" {
			t.Fatal("incorrect heartbeat authentication or endpoint")
		}
		var raw json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&raw); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{gpu.BaseURL, paid.BaseURL, paid.KeyEnv, "provider-secret", "device-token"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("heartbeat leaked private backend data")
			}
		}
		if err := json.Unmarshal(raw, &beat); err != nil {
			t.Fatal(err)
		}
		// A legacy Worker ignores configured_resources and still sees only live routes.
		var legacy struct {
			Resources []resourceAdvert `json:"resources"`
		}
		if err := json.Unmarshal(raw, &legacy); err != nil || len(legacy.Resources) != len(beat.Resources) {
			t.Fatal("legacy heartbeat changed", err)
		}
		return respond(200, "{}"), nil
	})
	publish := func() {
		t.Helper()
		if err := host.sendHeartbeat(context.Background(), true); err != nil {
			t.Fatal(err)
		}
	}
	publish()
	if len(beat.Configured) != 2 || len(beat.Resources) != 1 || beat.Resources[0].ID != gpu.ID || !slices.Equal(beat.Resources[0].Models, []string{gpu.Model}) || !slices.Equal(beat.Configured[0].Models, gpu.Models) || !slices.Equal(beat.Configured[1].Models, paid.Models) {
		t.Fatalf("incomplete or unroutable advert: %+v", beat)
	}
	for _, r := range beat.Configured {
		if r.BaseURL != host.cfg.AdvertiseURL+"/peer/"+r.ID+"/v1" {
			t.Fatal("wrong scoped peer URL")
		}
	}
	host.paused = true
	publish()
	if len(beat.Configured) != 2 || len(beat.Resources) != 0 {
		t.Fatal("pausing removed inventory or left a live route")
	}
	host.cfg.Resources = []Resource{paid}
	publish()
	if len(beat.Configured) != 1 || beat.Configured[0].ID != "paid" {
		t.Fatal("removed resource remained shared")
	}
	host.cfg.Contribute = false
	publish()
	if beat.Configured == nil || beat.Resources == nil || len(beat.Configured) != 0 || len(beat.Resources) != 0 {
		t.Fatal("unsharing must withdraw both lists explicitly")
	}
}

func TestOfflineRelaySnapshotIsVisibleButCannotRoute(t *testing.T) {
	a := testAgent(t)
	a.cfg.ControlURL = "https://control.test"
	a.ident = Identity{a.cfg.ControlURL, "viewer-token"}
	models := []string{"org/first", "org/second"}
	remote := Peer{ID: "paid", Name: "My shared OpenRouter", Kind: "openrouter", Model: models[0], Models: models, ConfiguredModels: models, BaseURL: "https://my-relay.test/peer/paid/v1", DeviceName: "Laptop"}
	// First receive an offline descriptor with no ticket, then simulate an old
	// snapshot that still has a ticket while the laptop sleeps quietly.
	for _, silent := range []bool{false, true} {
		remote.Online = silent
		if silent {
			remote.Token = "expired-ticket"
			remote.InFlight = 1
			remote.ConfiguredModels = nil
		}
		snap := Snapshot{Team: Team{ID: "team"}, Resources: []Peer{remote}}
		body, _ := json.Marshal(snap)
		a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) { return respond(200, string(body)), nil })
		if err := a.refreshSnapshot(context.Background()); err != nil {
			t.Fatal(err)
		}
		if silent {
			a.seen = time.Now().Add(-2 * time.Minute)
		}
		w := localCall(a, "GET", "/admin/status", "", a.admin)
		var result struct {
			Resources []Peer `json:"resources"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if w.Code != 200 || len(result.Resources) != 1 {
			t.Fatalf("missing inventory: %s", w.Body.String())
		}
		p := result.Resources[0]
		if p.ID != "paid" || p.Online || len(p.Models) != 0 || !slices.Equal(p.ConfiguredModels, models) || p.InFlight != 0 || p.Token != "" || p.BaseURL != "" || p.DeviceName != "Laptop" {
			t.Fatalf("incorrect offline status: %+v", p)
		}
		if w := localCall(a, "GET", "/v1/models", "", ""); strings.Contains(w.Body.String(), "org/second") {
			t.Fatal("offline model listed as live")
		}
		a.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
			t.Fatal("dispatched to an offline relay")
			return nil, nil
		})
		if w := localCall(a, "POST", "/v1/chat/completions", chatWith(models[1]), ""); w.Code != 503 {
			t.Fatalf("offline model should be unavailable, got %d: %s", w.Code, w.Body.String())
		}
	}
}

func TestGracefulStopWithdrawsOnlyLiveResources(t *testing.T) {
	a := testAgent(t)
	r := gpu("gpu")
	a.listen = "127.0.0.1:0"
	a.cfg.ControlURL = "https://control.test"
	a.ident = Identity{a.cfg.ControlURL, "device-key"}
	a.cfg.Contribute = true
	a.cfg.AdvertiseURL = "https://my-relay.test"
	a.cfg.PeerListen = "127.0.0.1:0"
	a.cfg.Resources = []Resource{r}
	ready := make(chan struct{})
	var once sync.Once
	var beats []heartbeatBody
	var mu sync.Mutex
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/gpu/v1/models":
			return respond(200, `{"data":[{"id":"actual-gpu"}]}`), nil
		case "/v1/heartbeat":
			var b heartbeatBody
			if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
				t.Error(err)
			}
			mu.Lock()
			beats = append(beats, b)
			mu.Unlock()
			if len(b.Resources) > 0 {
				once.Do(func() { close(ready) })
			}
		case "/v1/snapshot":
			return respond(200, `{"team":{"id":"team"},"resources":[]}`), nil
		}
		return respond(200, "{}"), nil
	})
	done := make(chan error, 1)
	go func() { done <- a.run() }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("server stopped early: %v", err)
	case <-time.After(4 * time.Second):
		a.cancel()
		t.Fatal("contributor did not advertise")
	}
	a.cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("shutdown hung")
	}
	mu.Lock()
	defer mu.Unlock()
	last := beats[len(beats)-1]
	if len(beats) < 2 || len(last.Resources) != 0 || len(last.Configured) != 1 || last.Configured[0].ID != r.ID {
		t.Fatalf("shutdown lost configuration or retained routing: %+v", last)
	}
}
