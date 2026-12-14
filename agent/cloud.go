package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"
)

func callJSON(ctx context.Context, client *http.Client, method, raw, token string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, e := json.Marshal(in)
		if e != nil {
			return 0, e
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, raw, body)
	if e != nil {
		return 0, e
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, e := client.Do(req)
	if e != nil {
		return 0, errors.New("service unreachable or timed out")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("service returned HTTP %d", resp.StatusCode)
	}
	if out != nil && resp.StatusCode != 202 {
		limit := int64(4 << 20)
		if strings.HasSuffix(req.URL.Path, "/v1/models") {
			limit = 16 << 20
		}
		if strings.TrimRight(req.URL.Path, "/") == "/v1/snapshot" {
			limit = 32 << 20
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if int64(len(b)) > limit {
			return resp.StatusCode, errors.New("service response exceeds size limit")
		}
		if e != nil {
			return resp.StatusCode, e
		}
		if e = json.Unmarshal(b, out); e != nil {
			return resp.StatusCode, errors.New("invalid service response")
		}
	}
	return resp.StatusCode, nil
}
func (a *Agent) cloud(ctx context.Context, path string, in, out any) (int, error) {
	u, t := a.credentials()
	if t == "" {
		return 0, errors.New("enroll this device first")
	}
	m := "GET"
	if in != nil {
		m = "POST"
	}
	return callJSON(ctx, a.jsonClient, m, strings.TrimRight(u, "/")+path, t, in, out)
}
func (a *Agent) refreshSnapshot(ctx context.Context) error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	return a.fetchSnapshot(ctx)
}
func (a *Agent) fetchSnapshot(ctx context.Context) error {
	url, token := a.credentials()
	var s Snapshot
	status, e := callJSON(ctx, a.jsonClient, "GET", strings.TrimRight(url, "/")+"/v1/snapshot", token, nil, &s)
	if e == nil && s.Team.ID == "" {
		e = errors.New("discovery returned no team")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if url != a.cfg.ControlURL || token != a.ident.Token {
		return errors.New("enrollment changed")
	}
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Retain previously issued grants across transient control-plane outages.
		// A denial or incompatible response invalidates the directory immediately.
		if a.snap.GrantMode != localGrantMode || (status > 0 && status < 500 && status != 429) {
			a.snap = Snapshot{}
		}
		if status == 401 {
			a.ident = Identity{}
			_ = saveData(a.dir, "identity.json", a.ident)
		}
		a.cloudErr = e.Error()
		return e
	}
	a.snap = s
	a.seen = time.Now()
	a.cloudErr = ""
	return nil
}

type modelHealth struct {
	available []string
	detail    string
}

func (a *Agent) inspectModels(ctx context.Context, r Resource, private bool) modelHealth {
	client := a.jsonClient
	if private {
		if !r.privateEligible() {
			return modelHealth{[]string{}, "Excluded by private-only routing"}
		}
		client = a.privateJSONClient
	}
	key := os.Getenv(r.KeyEnv)
	if r.KeyEnv != "" && key == "" {
		return modelHealth{[]string{}, "configured key environment variable is unset"}
	}
	if r.Kind == "openrouter" {
		if _, err := a.verifyCredit(ctx, r, key); err != nil {
			return modelHealth{[]string{}, err.Error()}
		}
	}
	ids, err := listBackendModels(ctx, client, r.BaseURL, key)
	if r.Kind == "openai" && errors.Is(err, errNoCatalog) {
		return modelHealth{selected(r.Models, r.Model), "Catalog unavailable. Using configured model IDs."}
	}
	if err != nil {
		return modelHealth{[]string{}, err.Error()}
	}
	live := map[string]bool{}
	for _, id := range ids {
		live[id] = true
	}
	result := modelHealth{available: []string{}}
	want := selected(r.Models, r.Model)
	for _, id := range want {
		if live[id] {
			result.available = append(result.available, id)
		}
	}
	if len(result.available) < len(want) {
		result.detail = fmt.Sprintf("%d of %d selected models are available", len(result.available), len(want))
	}
	return result
}
func (a *Agent) syncOnce() {
	a.mu.RLock()
	c := a.cfg
	a.mu.RUnlock()
	answers := make([]modelHealth, len(c.Resources))
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(a.ctx, 4*time.Second)
	defer cancel()
	for i, r := range c.Resources {
		wg.Add(1)
		go func() { defer wg.Done(); answers[i] = a.inspectModels(ctx, r, c.PrivateOnly) }()
	}
	wg.Wait()
	hs := map[string]bool{}
	details := map[string]string{}
	available := map[string][]string{}
	for i, r := range c.Resources {
		available[r.ID] = answers[i].available
		hs[r.ID] = len(answers[i].available) > 0
		details[r.ID] = answers[i].detail
	}
	a.mu.Lock()
	if !reflect.DeepEqual(c, a.cfg) {
		a.mu.Unlock()
		return
	}
	a.availableModels = available
	a.health = hs
	a.healthDetail = details
	a.mu.Unlock()
	a.publishCapacity(true)
}
func (a *Agent) publishCapacity(refresh bool) {
	_, token := a.credentials()
	if token == "" {
		return
	}
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	a.mu.Lock()
	if !refresh && !a.capacityDirty {
		a.mu.Unlock()
		return
	}
	a.capacityDirty = false
	a.mu.Unlock()
	e := a.sendHeartbeat(a.ctx, true)
	if refresh {
		_ = a.fetchSnapshot(a.ctx)
	}
	if e != nil {
		a.mu.Lock()
		a.cloudErr = "heartbeat: " + e.Error()
		a.mu.Unlock()
	}
}

// The legacy resources list stays a live routing advertisement. The separate
// inventory contains only team-facing metadata, even for paid providers.
type resourceAdvert struct {
	PrivatePeer   bool     `json:"private_peer,omitempty"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Model         string   `json:"model"`
	Models        []string `json:"models"`
	BaseURL       string   `json:"base_url"`
	MaxConcurrent int      `json:"max_concurrent"`
	InFlight      int      `json:"in_flight"`
}
type heartbeatBody struct {
	Resources  []resourceAdvert `json:"resources"`
	Configured []resourceAdvert `json:"configured_resources"`
}

func (a *Agent) heartbeatLocked(serving bool) heartbeatBody {
	body := heartbeatBody{[]resourceAdvert{}, []resourceAdvert{}}
	c := a.cfg
	if !c.Contribute {
		return body
	}
	limits := backendLimits(c.Resources)
	for _, r := range c.Resources {
		cfg := resourceAdvert{PrivatePeer: r.privateEligible() && privateTargetURL(c.AdvertiseURL, false), ID: r.ID, Name: r.Name, Kind: r.Kind, Model: r.Model, Models: selected(r.Models, r.Model), BaseURL: strings.TrimRight(c.AdvertiseURL, "/") + "/peer/" + r.ID + "/v1", MaxConcurrent: limits[r.slotKey()]}
		// Older control planes and peers use "llama" for all private-capable
		// Chat Completions relays. Do not publish the provider URL or key.
		if cfg.Kind == "openai" {
			cfg.Kind = "llama"
		}
		body.Configured = append(body.Configured, cfg)
		if serving && a.acceptsPeerLocked(r.ID) && a.health[r.ID] && (!c.PrivateOnly || cfg.PrivatePeer) {
			if models := a.modelsLocked(r); len(models) > 0 {
				live := cfg
				live.Model = models[0]
				live.Models = models
				live.InFlight = a.occupancy[r.slotKey()]
				body.Resources = append(body.Resources, live)
			}
		}
	}
	return body
}
func (a *Agent) sendHeartbeat(ctx context.Context, serving bool) error {
	a.mu.RLock()
	origin, id := a.cfg.ControlURL, a.ident
	if id.URL != origin || id.Token == "" {
		a.mu.RUnlock()
		return nil
	}
	body := a.heartbeatLocked(serving)
	a.mu.RUnlock()
	_, err := callJSON(ctx, a.jsonClient, "POST", strings.TrimRight(origin, "/")+"/v1/heartbeat", id.Token, body, nil)
	return err
}
func (a *Agent) syncLoop() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	updates := time.NewTicker(2 * time.Second)
	defer updates.Stop()
	a.syncOnce()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			a.syncOnce()
		case <-a.wake:
			a.syncOnce()
		case <-updates.C:
			a.publishCapacity(false)
		}
	}

}

type enrollment struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	URI        string `json:"verification_uri"`
}

func (a *Agent) startEnroll(ctx context.Context) (enrollment, error) {
	a.mu.Lock()
	if a.enrolling {
		a.mu.Unlock()
		return enrollment{}, errors.New("an enrollment is already pending")
	}
	c := a.cfg
	if c.ControlURL == "" {
		a.mu.Unlock()
		return enrollment{}, errors.New("set a Cloudflare control URL first")
	}
	a.enrolling = true
	a.mu.Unlock()
	var r enrollment
	_, e := callJSON(ctx, a.jsonClient, "POST", strings.TrimRight(c.ControlURL, "/")+"/v1/enroll/start", "", map[string]string{"name": c.DeviceName}, &r)
	if e == nil && (r.DeviceCode == "" || r.UserCode == "" || permittedURL(r.URI, false) != nil) {
		e = errors.New("invalid enrollment response")
	}
	if e != nil {
		a.mu.Lock()
		a.enrolling = false
		a.mu.Unlock()
	}
	return r, e
}
func (a *Agent) pollEnrollment(code string) error {
	defer func() { a.mu.Lock(); a.enrolling = false; a.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	u, _ := a.credentials()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return errors.New("enrollment expired or cancelled")
		case <-tick.C:
		}
		var result struct {
			Token string `json:"token"`
		}
		st, e := callJSON(ctx, a.jsonClient, "POST", strings.TrimRight(u, "/")+"/v1/enroll/poll", "", map[string]string{"device_code": code}, &result)
		if st == 202 || st == 429 || st >= 500 || st == 0 {
			continue
		}
		if e != nil {
			return e
		}
		if st != 200 || result.Token == "" {
			return errors.New("no device credential returned")
		}
		id := Identity{u, result.Token}
		if e = saveData(a.dir, "identity.json", id); e != nil {
			return e
		}
		a.mu.Lock()
		a.ident = id
		a.snap = Snapshot{}
		a.cloudErr = ""
		a.mu.Unlock()
		a.signal()
		return nil
	}
}
