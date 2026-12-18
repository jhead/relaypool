package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

type candidate struct {
	peer    Peer
	backend Resource
}

func (c candidate) slotKey() string {
	if c.peer.Local {
		return c.backend.slotKey()
	}
	return "peer:" + c.peer.ID
}

// Pool names contain no colons. Prefixing any exact ID with pool:auto:
// also escapes pool-name or reserved-prefix collisions in upstream IDs.
func (a *Agent) targetLocked(selector, direct string) (pool, model string) {
	if direct != "" {
		return "auto", selector
	}
	if strings.HasPrefix(selector, "pool:") {
		pool, model, ok := strings.Cut(strings.TrimPrefix(selector, "pool:"), ":")
		if ok && idPattern.MatchString(pool) && validModelID(model) {
			return pool, model
		}
		return "", ""
	}
	if selector == "auto" {
		return selector, ""
	}
	for _, p := range a.cfg.Pools {
		if p.Name == selector {
			return selector, ""
		}
	}
	return "auto", selector
}
func foldModelID(id string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, id)
}

// Match within one resource and return the spelling its upstream accepts.
func resolveModelID(ids []string, requested string) string {
	if slices.Contains(ids, requested) {
		return requested
	}
	key := foldModelID(requested)
	match := ""
	for _, id := range ids {
		if foldModelID(id) != key {
			continue
		}
		if match != "" && id != match {
			return ""
		}
		match = id
	}
	return match
}

func (a *Agent) candidatesLocked(pool, direct, exact string) ([]candidate, bool) {
	peers := a.peersLocked()
	resources := map[string]Resource{}
	for _, r := range a.cfg.Resources {
		resources[r.ID] = r
	}
	strategy := "least_busy"
	if pool != "auto" && direct == "" {
		var found *Pool
		for i := range a.cfg.Pools {
			if a.cfg.Pools[i].Name == pool {
				found = &a.cfg.Pools[i]
				break
			}
		}
		if found == nil {
			return nil, false
		}
		strategy = found.Strategy
		byID := map[string]Peer{}
		for _, p := range peers {
			byID[p.ID] = p
		}
		peers = nil
		for _, id := range found.Members {
			if p, ok := byID[id]; ok {
				peers = append(peers, p)
			}
		}
	}
	known := exact == ""
	var ordered []candidate
	for _, p := range peers {
		if direct != "" && (!p.Local || p.ID != direct) {
			continue
		}
		r := resources[p.ID]
		if exact != "" {
			// Router clients can use either spelling. Peer ingress receives the
			// already-resolved ID and still requires exact authorization.
			actual := exact
			if direct == "" {
				actual = resolveModelID(p.ConfiguredModels, exact)
			}
			if actual != "" && slices.Contains(p.ConfiguredModels, actual) {
				known = true
			}
			if actual == "" || !slices.Contains(p.Models, actual) {
				continue
			}
			known = true
			p.Model = actual
		}
		if p.Paused {
			continue
		}
		if !p.Online {
			if _, probed := a.health[p.ID]; !p.Local || probed {
				continue
			}
		}
		r.Model = p.Model
		ordered = append(ordered, candidate{p, r})
	}
	if strategy == "least_busy" {
		sort.SliceStable(ordered, func(i, j int) bool {
			x, y := ordered[i].peer, ordered[j].peer
			if pool == "auto" && hostedProvider(x.Kind) != hostedProvider(y.Kind) {
				return hostedProvider(y.Kind)
			}
			xLoad, yLoad := x.InFlight*y.MaxConcurrent, y.InFlight*x.MaxConcurrent
			if xLoad != yLoad {
				return xLoad < yLoad
			}
			return pool == "auto" && x.Local && !y.Local
		})
	}
	return ordered, known
}
func (r Resource) keyScope(key string) string {
	h := sha256.Sum256([]byte(key))
	prefix := "or-" // Preserve existing OpenRouter rate history.
	if r.Kind == "openai_api" {
		prefix = "openai-"
	}
	return prefix + hex.EncodeToString(h[:])
}
func (a *Agent) reserve(r Resource, key string) error {
	if r.RPM == 0 {
		return nil
	}
	scope := r.ID
	if hostedProvider(r.Kind) {
		scope = r.keyScope(key)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UnixMilli()
	cut := now - 60000
	next := map[string][]int64{}
	for k, ts := range a.hits {
		for _, t := range ts {
			if t > cut {
				next[k] = append(next[k], t)
			}
		}
	}
	if len(next[scope]) >= r.RPM {
		return errors.New("resource rate limit reached")
	}
	next[scope] = append(next[scope], now)
	if e := saveData(a.dir, "rate.json", next); e != nil {
		return errors.New("could not persist rate reservation")
	}
	a.hits = next
	return nil
}
func (a *Agent) finish(id, status string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	item := a.active[id]
	delete(a.active, id)
	item.Status = status
	a.history = append([]Work{item}, a.history...)
	if len(a.history) > 32 {
		a.history = a.history[:32]
	}
}
func (a *Agent) route(w http.ResponseWriter, r *http.Request, direct string, privatePath bool) {
	privateHost := a.privateOnly()
	strict := privatePath || privateHost
	if direct != "" && privateHost {
		addr, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if err := verifyPrivatePeer(r.Context(), r.RemoteAddr, addr); err != nil {
			reject(w, 403, "private-only contributor requires a verified incoming Tailscale connection")
			return
		}
	}

	var body map[string]json.RawMessage
	if !decodeInference(w, r, &body) {
		return
	}
	var pool string
	if json.Unmarshal(body["model"], &pool) != nil || pool == "" {
		reject(w, 400, "model must be a pool name")
		return
	}
	a.mu.RLock()
	pool, exact := a.targetLocked(pool, direct)
	a.mu.RUnlock()
	trace := a.beginTrace(pool, direct)
	defer trace.finish()
	w = trace.writer(w)
	responses := strings.HasSuffix(strings.TrimRight(r.URL.Path, "/"), "/v1/responses")
	messages := direct == "" && r.URL.Path == "/v1/messages"
	var chat map[string]json.RawMessage
	var output *chatOutput
	var translationErr error
	if !responses && !messages && len(body["messages"]) == 0 {
		reject(w, 400, "messages are required")
		return
	}
	// Validate incoming peer traffic before selecting a slot. Check the
	// actual destination below before allowing any image references through.
	incoming := chatRules{allowImages: true}
	if direct != "" && !responses {
		if e := incoming.validate(body); e != nil {
			reject(w, 400, e.Error())
			return
		}
	}
	a.mu.Lock()
	if a.paused || direct != "" && !a.acceptsPeerLocked(direct) {
		a.mu.Unlock()
		reject(w, 503, "routing is paused or contribution disabled")
		return
	}
	if len(a.active) >= 4096 {
		a.mu.Unlock()
		w.Header().Set("Retry-After", "1")
		w.Header().Set("X-RelayPool-Reason", "capacity")
		reject(w, 429, "router at capacity; retry shortly")
		return
	}
	work := Work{ID: randomID(8), Pool: pool, Started: time.Now().UTC(), Status: "running"}
	a.active[work.ID] = work
	a.mu.Unlock()
	result := "failed"
	defer func() { a.finish(work.ID, result) }()
	// Legacy directories require an online authorization refresh before peer dispatch.
	refreshed := false
	tried := map[string]bool{}
	capacityLimited := false
	// Older team hosts can still report a local reservation denial.
	budgetLimited := false
	var providerError json.RawMessage
	code, reason := 503, "no online resource in this pool"
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	var heldKey string
	var heldLocal bool
	release := func() {
		if heldKey == "" {
			return
		}
		a.mu.Lock()
		a.occupancy[heldKey]--
		if a.occupancy[heldKey] == 0 {
			delete(a.occupancy, heldKey)
		}
		if heldLocal && a.cfg.Contribute {
			a.capacityDirty = true
		}
		a.mu.Unlock()
		heldKey = ""
	}
	defer release()
	skipped := map[string]bool{}
	for {
		release()
		if ctx.Err() != nil {
			result = trace.cancel(499)
			return
		}
		a.mu.Lock()
		if direct != "" && a.cfg.PrivateOnly && !privateHost {
			a.mu.Unlock()
			reject(w, 403, "private-only routing was enabled; reconnect over Tailscale")
			return
		}
		strict = strict || a.cfg.PrivateOnly
		candidates, known := a.candidatesLocked(pool, direct, exact)
		var c, hintedBusy candidate
		var busy []Peer
		for _, next := range candidates {
			p := next.peer
			if strict && !p.PrivateEligible {
				continue
			}
			if tried[p.ID] {
				continue
			}
			if a.occupancy[next.slotKey()] >= p.MaxConcurrent {
				busy = append(busy, p)
				continue
			}
			if !p.Local && p.InFlight >= p.MaxConcurrent {
				// A stale heartbeat may still report a just-released slot. Try the owner
				// once if every other candidate is exhausted.
				if hintedBusy.peer.ID == "" {
					hintedBusy = next
				}
				continue
			}
			c = next
			break
		}
		if c.peer.ID == "" || pool == "auto" && hostedProvider(c.peer.Kind) && hintedBusy.peer.ID != "" && !hostedProvider(hintedBusy.peer.Kind) {
			// Probe hardware with a potentially stale full heartbeat before incurring cost.
			c = hintedBusy
		}
		paused := a.paused || direct != "" && !a.acceptsPeerLocked(direct)
		if a.snap.GrantMode == localGrantMode {
			refreshed = true
		}
		if !paused && c.peer.ID != "" && (c.peer.Local || refreshed) {
			heldKey = c.slotKey()
			heldLocal = c.peer.Local
			a.occupancy[heldKey]++
			if c.peer.Local && a.cfg.Contribute {
				a.capacityDirty = true
			}
			work.Resource = c.peer.ID
			a.active[work.ID] = work
		}
		a.mu.Unlock()
		for _, p := range busy {
			if !skipped[p.ID] {
				trace.skip(p, "capacity")
				skipped[p.ID] = true
			}
		}
		if strict && len(tried) == 0 && code == 503 {
			reason = "no eligible private inference route for this model or pool"
		}
		if c.peer.ID == "" && len(busy) > 0 {
			code = 429
			reason = "all available pool members are at capacity; retry shortly"
			capacityLimited = true
		}
		if paused {
			reject(w, 503, "routing is paused")
			return
		}
		if !known {
			reject(w, 404, "unknown model or pool")
			return
		}
		if c.peer.ID == "" {
			break
		}
		if !c.peer.Local && !refreshed {
			refreshed = true
			_ = a.refreshSnapshot(ctx)
			continue
		}
		if incoming.hasImage && !hostedProvider(c.backend.Kind) {
			reject(w, 400, "shared image input requires an OpenRouter or OpenAI resource")
			return
		}
		tried[c.peer.ID] = true
		native := responses && c.peer.Kind == "openai_api"
		// A peer can have a stale directory entry. Never translate a native
		// peer request or forward it to a replacement backend.
		if direct != "" && responses && !native {
			reject(w, 400, "shared Responses requires an OpenAI API resource")
			return
		}
		payload := body
		adapt := messages || responses && !native
		if adapt {
			if chat == nil && translationErr == nil {
				chat, output, translationErr = adaptChat(w, body, messages)
			}
			if translationErr != nil {
				if len(tried) == 1 {
					code, reason = 400, translationErr.Error()
				}
				continue
			}
			payload = chat
		}
		providerError = nil
		trace.startAttempt(c.peer)
		if native && (direct != "" || !c.peer.Local) {
			var err error
			payload, err = sharedResponses(body)
			if err != nil {
				trace.endAttempt(400, "rejected")
				code, reason = 400, err.Error()
				continue
			}
		}
		resp, retry, st, e := a.attempt(ctx, payload, c, strict, native)
		if e != nil {
			if ctx.Err() != nil {
				result = trace.cancel(499)
				return
			}
			budgetLimited = false
			trace.endAttempt(st, attemptReason(st))
			reason = e.Error()
			code = st
			if retry {
				continue
			}
			reject(w, st, reason)
			return
		}
		// Authentication errors can echo credential details. Keep them off
		// the relay and out of local client logs.
		if c.backend.Kind == "openai_api" && (resp.StatusCode == 401 || resp.StatusCode == 403) {
			resp.Body.Close()
			code, reason = resp.StatusCode, "OpenAI denied access. Check the API key and project permissions on the host."
			trace.endAttempt(code, "rejected")
			continue
		}
		if resp.StatusCode == 404 || (c.peer.Kind == "openrouter" && (resp.StatusCode == 402 || resp.StatusCode == 403)) || resp.StatusCode == 429 || resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
			code = resp.StatusCode
			// OpenRouter reports unsupported image input as a 404. Keep its
			// explanation if no fallback succeeds, including across a team relay.
			if code == 404 && hostedProvider(c.peer.Kind) || code == 429 && c.backend.Kind == "openai_api" && direct == "" {
				data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				if err == nil && json.Valid(data) {
					providerError = data
					if native && !c.peer.Local && code == 404 {
						var old struct{ Error struct{ Message string } }
						if json.Unmarshal(data, &old) == nil && old.Error.Message == "unknown route" {
							providerError = json.RawMessage(`{"error":{"message":"Update RelayPool on the OpenAI host to v0.2.18 or later for native Responses."}}`)
						}
					}
				}
			}
			reasonClass := attemptReason(code)
			budgetLimited = code == 429 && !c.peer.Local && resp.Header.Get("X-RelayPool-Reason") == "budget"
			if code == 429 && c.peer.Local {
				reasonClass = "upstream"
			}
			if code == 429 && resp.Header.Get("X-RelayPool-Reason") == "capacity" {
				reasonClass = "capacity"
				capacityLimited = true
			}
			trace.endAttempt(code, reasonClass)
			reason = fmt.Sprintf("%s returned HTTP %d", c.peer.Name, code)
			if budgetLimited {
				reason = c.peer.Name + " reached its local RelayPool budget limit"
			}
			resp.Body.Close()
			continue
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			resp.Body.Close()
			trace.endAttempt(502, "upstream")
			reject(w, 502, "upstream redirect refused")
			return
		}
		if adapt {
			w = output
			defer output.finish()
		}
		ct := resp.Header.Get("Content-Type")
		trace.response(resp.StatusCode)
		observed := trace.observe(resp.Body, ct)
		observed.multiChoice = body["n"] != nil && string(body["n"]) != "1"
		if strings.HasPrefix(ct, "text/event-stream") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(resp.StatusCode)
		controller := http.NewResponseController(w)
		controller.Flush()
		copied := copyStream(w, controller, observed)
		result = trace.complete(resp.StatusCode, copied, ctx.Err())
		resp.Body.Close()
		return
	}
	if providerError != nil && (code == 404 || code == 429 && !capacityLimited) {
		send(w, code, providerError)
		return
	}
	if code == 429 && !capacityLimited && budgetLimited {
		w.Header().Set("X-RelayPool-Reason", "budget")
	}
	if code == 429 && capacityLimited {
		w.Header().Set("Retry-After", "1")
		w.Header().Set("X-RelayPool-Reason", "capacity")
	}
	reject(w, code, reason)
}
func attemptReason(status int) string {
	switch status {
	case 429:
		return "rejected"
	case 402:
		return "rejected"
	case 403:
		return "rejected"
	case 400:
		return "rejected"
	case 503:
		return "unavailable"
	case 504:
		return "unavailable"
	default:
		return "upstream"
	}
}
func copyStream(w http.ResponseWriter, c *http.ResponseController, src *usageReader) error {
	buf := make([]byte, 32*1024)
	for {
		n, e := src.Read(buf)
		if n > 0 {
			c.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if written, err := w.Write(buf[:n]); err != nil {
				return err
			} else if written != n {
				return io.ErrShortWrite
			}
			if err := c.Flush(); err != nil {
				if !errors.Is(err, http.ErrNotSupported) {
					return err
				}
			} else if src.terminal {
				// Only count terminal events successfully flushed to the client.
				src.trace.delivered = true
			}
			c.SetWriteDeadline(time.Time{})
		}
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
	}
}

func (a *Agent) attempt(ctx context.Context, body map[string]json.RawMessage, c candidate, strict, nativeResponses bool) (*http.Response, bool, int, error) {
	client := a.client
	path := "/chat/completions"
	if strict {
		if c.peer.Local && !c.backend.privateEligible() || !c.peer.Local && !c.peer.privateRelayEligible() {
			return nil, true, 503, errPrivateTarget
		}
		if err := validateSharedChat(body); err != nil {
			return nil, true, 400, err
		}
		client = a.privateClient
		if !c.peer.Local {
			path = "/private/chat/completions"
		}
	}
	// Keep per-backend request translations isolated across fallback attempts.
	outgoing := make(map[string]json.RawMessage, len(body)+2)
	for k, v := range body {
		outgoing[k] = v
	}
	body = outgoing
	base, key := c.peer.BaseURL, c.peer.Token
	if nativeResponses {
		path = "/responses"
	}
	if c.peer.Local {
		if !nativeResponses && string(body["stream"]) == "true" {
			options := map[string]json.RawMessage{}
			if raw, ok := body["stream_options"]; ok {
				_ = json.Unmarshal(raw, &options)
			}
			if options != nil && options["include_usage"] == nil {
				options["include_usage"] = json.RawMessage("true")
				body["stream_options"], _ = json.Marshal(options)
			}
		}
		r := c.backend
		base = r.BaseURL
		key = os.Getenv(r.KeyEnv)
		if r.KeyEnv != "" && key == "" {
			return nil, true, 503, fmt.Errorf("%s lacks its configured key", r.Name)
		}
		if r.Kind == "openai_api" && !nativeResponses && body["max_tokens"] != nil && body["max_completion_tokens"] == nil {
			body["max_completion_tokens"] = body["max_tokens"]
			delete(body, "max_tokens")
		}
		if r.Kind == "openrouter" {
			rules := chatRules{allowImages: true}
			if e := rules.validate(body); e != nil {
				return nil, true, 400, e
			}
			if err := a.verifyCredit(ctx, r, key); err != nil {
				return nil, true, 429, err
			}
			// Only adapt the effort spelling on the final hop. OpenRouter chooses
			// its providers and defaults, including the output limit when omitted.
			if effort := body["reasoning_effort"]; effort != nil {
				body["reasoning"], _ = json.Marshal(map[string]json.RawMessage{"effort": effort})
				delete(body, "reasoning_effort")
			}
		}
		if e := a.reserve(r, key); e != nil {
			return nil, true, 429, e
		}
	} else if !nativeResponses {
		rules := chatRules{allowImages: hostedProvider(c.peer.Kind)}
		if e := rules.validate(body); e != nil {
			return nil, true, 400, e
		}
	}
	body["model"], _ = json.Marshal(c.peer.Model)
	raw, e := json.Marshal(body)
	if e != nil {
		return nil, false, 400, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", base+path, bytes.NewReader(raw))
	if e != nil {
		return nil, false, 502, e
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, e := client.Do(req)
	if e != nil {
		var op *net.OpError
		if errors.As(e, &op) && op.Op == "dial" {
			return nil, true, 503, fmt.Errorf("%s is unreachable", c.peer.Name)
		}

		// Delivery may have succeeded. Never replay an ambiguous transport failure.
		return nil, false, 502, errors.New("upstream connection interrupted")
	}
	return resp, false, 0, nil
}
