package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func contributor(t *testing.T) *Agent {
	a := testAgent(t)
	setPool(a, "ordered")
	a.cfg.ControlURL = "https://control.test"
	a.cfg.Contribute = true
	a.ident = Identity{a.cfg.ControlURL, "device-key"}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/access" {
			t.Errorf("unexpected cloud route %s", r.URL.Path)
		}
		return respond(200, "{}"), nil
	})
	return a
}
func peerCall(a *Agent, w http.ResponseWriter, ctx context.Context, body string) {
	r := httptest.NewRequest("POST", "http://contributor/peer/a/v1/chat/completions", strings.NewReader(strings.Replace(body, `"model":"custom"`, `"model":"actual-a"`, 1))).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer ticket")
	r.Header.Set("Content-Type", "application/json")
	a.peerHTTP(w, r)
}
func TestContributorSlotsSharedAcrossClientsAndStreams(t *testing.T) {
	a := contributor(t)
	a.cfg.Resources[0].MaxConcurrent = 2
	entered := make(chan struct{}, 2)
	var extra atomic.Int32
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/b/") {
			return respond(200, "spillover"), nil
		}
		// The third upstream handoff only happens after the first two streams end.
		i := extra.Add(1)
		if i > 2 {
			return respond(200, "slot reused"), nil
		}
		pr, pw := io.Pipe()
		go func() { fmt.Fprint(pw, "data: first\n\n"); <-r.Context().Done(); pw.CloseWithError(r.Context().Err()) }()
		entered <- struct{}{}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: pr}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for _, peer := range []bool{false, true} {
		wg.Add(1)
		go func(peer bool) {
			defer wg.Done()
			w := httptest.NewRecorder()
			if peer {
				peerCall(a, w, ctx, chat)
				return
			}
			r := httptest.NewRequest("POST", "http://localhost/v1/chat/completions", strings.NewReader(chat)).WithContext(ctx)
			r.Header.Set("Content-Type", "application/json")
			a.localHTTP(w, r)
		}(peer)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("two concurrent streams did not start")
		}
	}
	peers := a.status()["resources"].([]Peer)
	if peers[0].InFlight != 2 || peers[0].MaxConcurrent != 2 {
		t.Fatalf("stale local status %+v", peers[0])
	}
	w := httptest.NewRecorder()
	peerCall(a, w, context.Background(), chat)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || w.Header().Get("X-RelayPool-Reason") != "capacity" {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if v := localCall(a, "POST", "/v1/chat/completions", chat, ""); v.Code != 200 || v.Body.String() != "spillover" {
		t.Fatalf("ordered spillover %d %s", v.Code, v.Body.String())
	}
	cancel()
	wg.Wait()
	w = httptest.NewRecorder()
	peerCall(a, w, context.Background(), chat)
	if w.Code != 200 || w.Body.String() != "slot reused" {
		t.Fatalf("cancel did not release slot: %d %s", w.Code, w.Body.String())
	}
	if len(a.occupancy) != 0 {
		t.Fatalf("leaked slots %+v", a.occupancy)
	}
}
func TestSimultaneousBurstCannotOverbook(t *testing.T) {
	a := contributor(t)
	a.cfg.Resources = a.cfg.Resources[:1]
	a.cfg.Resources[0].MaxConcurrent = 2
	release := make(chan struct{})
	once := sync.Once{}
	defer once.Do(func() { close(release) })
	start := make(chan struct{})
	results := make(chan int, 48)
	var calls atomic.Int32
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) { calls.Add(1); <-release; return respond(200, "{}"), nil })
	for i := range 48 {
		go func() {
			<-start
			if i%2 == 0 {
				w := httptest.NewRecorder()
				peerCall(a, w, context.Background(), chat)
				results <- w.Code
				return
			}
			results <- localCall(a, "POST", "/v1/chat/completions", chat, "").Code
		}()
	}
	close(start)
	for range 46 {
		select {
		case st := <-results:
			if st != 429 {
				t.Fatalf("expected 429, got %d", st)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("burst deadlocked or overbooked")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("%d upstream calls before release", calls.Load())
	}
	once.Do(func() { close(release) })
	for range 2 {
		if st := <-results; st != 200 {
			t.Fatal(st)
		}
	}
}
func TestRankingUsesFractionalOccupancy(t *testing.T) {
	a := testAgent(t)
	setPool(a, "least_busy")
	a.cfg.Resources[0].MaxConcurrent = 2
	a.cfg.Resources[1].MaxConcurrent = 4
	a.occupancy[a.cfg.Resources[0].slotKey()] = 1
	a.occupancy[a.cfg.Resources[1].slotKey()] = 1
	for _, pool := range []string{"auto", "custom"} {
		order, ok := a.candidatesLocked(pool, "", "")
		if !ok || order[0].peer.ID != "b" {
			t.Fatalf("%s failed to prefer lower relative occupancy", pool)
		}
	}
}
func TestStaleHeartbeatIsAHint(t *testing.T) {
	a := testAgent(t)
	a.cfg.ControlURL = "http://127.0.0.1:8088"
	a.ident = Identity{a.cfg.ControlURL, "consumer"}
	p := Peer{ID: "remote", Name: "Remote", Kind: "llama", Model: "m", Token: "ticket", BaseURL: "http://127.0.0.1:8089/peer/remote/v1", Online: true, InFlight: 1, MaxConcurrent: 1}
	a.snap = Snapshot{Team: Team{ID: "team"}, Resources: []Peer{p}}
	a.seen = time.Now()
	b, _ := json.Marshal(a.snap)
	a.jsonClient.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return respond(200, string(b)), nil })
	a.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return respond(200, "owner had capacity"), nil })
	w := localCall(a, "POST", "/v1/chat/completions", strings.Replace(chat, "custom", "auto", 1), "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
func TestAliasesOfOneBackendShareCapacity(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	a.cfg.Resources[1].BaseURL = a.cfg.Resources[0].BaseURL
	a.cfg.Resources[1].MaxConcurrent = 4
	key := a.cfg.Resources[0].slotKey()
	a.occupancy[key] = 1
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	if w.Code != 429 {
		t.Fatalf("aliased server could take a second request: %d", w.Code)
	}
	for _, p := range a.status()["resources"].([]Peer) {
		if p.InFlight != 1 || p.MaxConcurrent != 1 {
			t.Fatalf("aliased capacity wrong: %+v", p)
		}
	}
}
func TestCapacityHeartbeatSharesAggregateWithoutTickets(t *testing.T) {
	a := contributor(t)
	a.cfg.AdvertiseURL = "https://peer.example"
	a.health = map[string]bool{"a": true}
	a.cfg.Resources[0].MaxConcurrent = 3
	a.occupancy[a.cfg.Resources[0].slotKey()] = 2
	a.capacityDirty = true
	calls := 0
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var v struct {
			Resources []Peer `json:"resources"`
		}
		if r.URL.Path != "/v1/heartbeat" || json.NewDecoder(r.Body).Decode(&v) != nil || len(v.Resources) != 1 {
			t.Fatal("invalid heartbeat")
		}
		p := v.Resources[0]
		if p.MaxConcurrent != 3 || p.InFlight != 2 || p.Token != "" {
			t.Fatalf("wrong capacity publication: %+v", p)
		}
		return respond(200, "{}"), nil
	})
	a.publishCapacity(false)
	a.publishCapacity(false)
	if calls != 1 {
		t.Fatalf("expected one coalesced update, got %d", calls)
	}
}
