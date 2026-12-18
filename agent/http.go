package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
)

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func reject(w http.ResponseWriter, status int, msg string) {
	send(w, status, map[string]any{"error": map[string]string{"message": msg}})
}
func decode(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeLimited(w, r, dst, 2<<20)
}

// Allow base64 screenshots on inference routes without raising admin limits.
func decodeInference(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := decodeLimited(w, r, dst, 32<<20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			reject(w, 413, "inference request exceeds 32 MiB")
		} else {
			reject(w, 400, err.Error())
		}
		return false
	}
	return true
}

func decodeLimited(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		return errors.New("Content-Type application/json required")
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if e := d.Decode(dst); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}
func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if !strings.HasPrefix(v, "Bearer ") {
		return ""
	}
	return strings.TrimPrefix(v, "Bearer ")
}
func matches(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func (a *Agent) localHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, e := net.SplitHostPort(r.Host); e == nil {
		host = h
	}
	if !loopback(host) || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		reject(w, 403, "local clients only")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/admin/") {
		if !matches(a.admin, bearer(r)) {
			reject(w, 401, "admin token required")
			return
		}
		a.adminHTTP(w, r)
		return
	}
	if k := os.Getenv("RELAYPOOL_API_KEY"); k != "" && !matches(k, bearer(r)) {
		reject(w, 401, "inference key required")
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/models":
		a.mu.RLock()
		models := a.modelListLocked()
		a.mu.RUnlock()
		send(w, 200, map[string]any{"object": "list", "data": models})
	case "POST /v1/responses", "POST /v1/messages", "POST /v1/chat/completions":
		a.route(w, r, "", false)
	default:
		reject(w, 404, "unknown route")
	}
}
func (a *Agent) modelListLocked() []map[string]string {
	aliases := map[string]bool{"auto": true}
	ids := []string{"auto"}
	for _, p := range a.cfg.Pools {
		ids = append(ids, p.Name)
		aliases[p.Name] = true
	}
	exact := map[string]bool{}
	for _, p := range a.peersLocked() {
		if !p.Online || a.cfg.PrivateOnly && !p.PrivateEligible {
			continue
		}
		for _, m := range p.Models {
			if aliases[m] || strings.HasPrefix(m, "pool:") {
				m = "pool:auto:" + m
			}
			exact[m] = true
		}
	}
	names := make([]string, 0, len(exact))
	for id := range exact {
		names = append(names, id)
	}
	sort.Strings(names)
	ids = append(ids, names...)
	models := make([]map[string]string, 0, len(ids))
	for _, id := range ids {
		models = append(models, map[string]string{"id": id, "object": "model", "owned_by": "relaypool"})
	}
	return models
}
func (a *Agent) adminHTTP(w http.ResponseWriter, r *http.Request) {
	var e error
	if r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/admin/devices/") {
		id := strings.TrimPrefix(r.URL.Path, "/admin/devices/")
		if !idPattern.MatchString(id) {
			reject(w, 400, "invalid device ID")
			return
		}
		base, key := a.credentials()
		if key == "" {
			reject(w, 401, "enroll first")
			return
		}
		st, err := callJSON(r.Context(), a.jsonClient, "DELETE", strings.TrimRight(base, "/")+"/v1/devices/"+id, key, nil, nil)
		if err != nil {
			if st < 400 {
				st = 502
			}
			reject(w, st, err.Error())
			return
		}
		a.signal()
		send(w, 200, map[string]bool{"ok": true})
		return
	}
	st := 400
	switch r.Method + " " + r.URL.Path {
	case "GET /admin/discover":
		a.mu.RLock()
		c := a.cfg
		a.mu.RUnlock()
		send(w, 200, discoverLocal(r.Context(), a.privateJSONClient, c))
		return
	case "POST /admin/models":
		var query discoveryRequest
		if e = decode(w, r, &query); e == nil {
			var catalog modelCatalog
			catalog, e = a.discoverModels(r.Context(), query)
			if e == nil {
				send(w, 200, catalog)
				return
			}
		}
	case "POST /admin/reachability":
		a.checkResource(w, r)
		return
	case "GET /admin/private-only":
		a.mu.RLock()
		enabled := a.cfg.PrivateOnly
		a.mu.RUnlock()
		send(w, 200, map[string]bool{"private_only": enabled})
		return
	case "POST /admin/private-only":
		var change struct {
			Enabled *bool `json:"private_only"`
		}
		if e = decode(w, r, &change); e == nil {
			if change.Enabled == nil {
				e = errors.New("private_only required")
			} else {
				e = a.setPrivateMode(*change.Enabled)
			}
		}
	case "GET /admin/devices":
		var account struct {
			ID      string `json:"device_id"`
			Devices []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				LastSeen int64  `json:"last_seen"`
			} `json:"devices"`
		}
		st, e = a.cloud(r.Context(), "/v1/snapshot", nil, &account)
		if e == nil {
			send(w, 200, account)
			return
		}
	case "GET /admin/analytics":
		a.serveAnalytics(w, r)
		return
	case "GET /admin/status":
		send(w, 200, a.status())
		return
	case "GET /admin/config":
		a.mu.RLock()
		c := a.cfg
		a.mu.RUnlock()
		send(w, 200, c)
		return
	case "PUT /admin/config":
		var c Config
		if e = decode(w, r, &c); e == nil {
			e = a.setConfig(c)
		}
	case "POST /admin/pause":
		var change pauseChange
		if e = decode(w, r, &change); e == nil {
			e = a.setPause(change)
		}
	case "POST /admin/enroll/start":
		var v enrollment
		v, e = a.startEnroll(r.Context())
		if e == nil {
			go func() {
				if err := a.pollEnrollment(v.DeviceCode); err != nil {
					a.mu.Lock()
					a.cloudErr = err.Error()
					a.mu.Unlock()
				}
			}()
			send(w, 200, map[string]string{"verification_uri": v.URI, "user_code": v.UserCode})
			return
		}
	case "POST /admin/invites":
		var result struct {
			Code string `json:"code"`
		}
		st, e = a.cloud(r.Context(), "/v1/invites", struct{}{}, &result)
		if e == nil {
			send(w, 200, result)
			return
		}
	case "POST /admin/invites/join":
		var v struct {
			Code string `json:"code"`
		}
		if e = decode(w, r, &v); e == nil {
			a.syncMu.Lock()
			st, e = a.cloud(r.Context(), "/v1/invites/join", v, nil)
			if e == nil {
				a.mu.Lock()
				a.snap = Snapshot{}
				a.mu.Unlock()
				a.fetchSnapshot(r.Context())
				a.signal()
			}
			a.syncMu.Unlock()
		}
	default:
		reject(w, 404, "unknown route")
		return
	}
	if e != nil {
		if st < 400 || st > 599 {
			st = 400
		}
		reject(w, st, e.Error())
		return
	}
	send(w, 200, map[string]bool{"ok": true})
}
func (a *Agent) peerHTTP(w http.ResponseWriter, r *http.Request) {
	// Only this narrow inference handler is mounted on the non-loopback listener.
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	privatePath := len(parts) == 6 && parts[3] == "private" && parts[4] == "chat" && parts[5] == "completions"
	responsesPath := len(parts) == 4 && parts[3] == "responses"
	standardPath := len(parts) == 5 && parts[3] == "chat" && parts[4] == "completions"
	if r.Method != "POST" || !(standardPath || privatePath || responsesPath) || parts[0] != "peer" || !idPattern.MatchString(parts[1]) || parts[2] != "v1" {
		reject(w, 404, "unknown route")
		return
	}

	if r.Header.Get("Origin") != "" || bearer(r) == "" {
		reject(w, 401, "peer ticket required")
		return
	}
	a.mu.RLock()
	allowed := a.acceptsPeerLocked(parts[1])
	a.mu.RUnlock()
	if !allowed {
		reject(w, 503, "contribution unavailable")
		return
	}
	select {
	case a.accessSlots <- struct{}{}:
	default:
		reject(w, 429, "peer authorization is busy")
		return
	}
	st, e := a.authorizePeer(r.Context(), parts[1], bearer(r))
	<-a.accessSlots
	if e != nil || st != 200 {
		reject(w, 403, "peer ticket denied")
		return
	}
	a.route(w, r, parts[1], privatePath)
}

// This snapshot is for the local status display only. Always check the
// provider's current key limit and allowance again before dispatch.
type keyCredit struct{ used, limit float64 }

func (a *Agent) verifyCredit(ctx context.Context, r Resource, key string) error {
	if key == "" {
		return errors.New("OpenRouter key environment variable is unset")
	}
	var v struct {
		Data struct {
			Limit     *float64        `json:"limit"`
			Remaining *float64        `json:"limit_remaining"`
			Reset     json.RawMessage `json:"limit_reset"`
		} `json:"data"`
	}
	// Never share provider credentials outside OpenRouter. The base is validated on save.
	if _, e := callJSON(ctx, a.jsonClient, "GET", "https://openrouter.ai/api/v1/key", key, nil, &v); e != nil {
		return errors.New("OpenRouter credit limits could not be verified")
	}
	d := v.Data
	switch {
	case d.Limit == nil || *d.Limit <= 0:
		return errors.New("set a positive spending limit on the OpenRouter key")
	case *d.Limit > r.MonthlyUSD:
		return errors.New("the OpenRouter key limit exceeds the maximum key limit allowed for this resource")
	case d.Remaining == nil || *d.Remaining > *d.Limit:
		return errors.New("OpenRouter did not report the key’s remaining allowance")
	case *d.Remaining <= 0:
		return errors.New("the OpenRouter key has exhausted its spending allowance")
	case string(d.Reset) != "null" && string(d.Reset) != `"monthly"`:
		return errors.New("use a monthly or non-resetting limit on the OpenRouter key")
	}
	credit := keyCredit{used: math.Round((*d.Limit-*d.Remaining)*1e6) / 1e6, limit: *d.Limit}
	a.mu.Lock()
	a.credits[r.keyScope(key)] = credit
	a.mu.Unlock()
	return nil
}
