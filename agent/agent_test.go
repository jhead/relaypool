package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func respond(st int, body string) *http.Response {
	return &http.Response{StatusCode: st, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}
func testAgent(t *testing.T) *Agent {
	t.Helper()
	t.Setenv("RELAYPOOL_LISTEN", "")
	t.Setenv("RELAYPOOL_API_KEY", "")
	a, e := openAgent(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Close)
	return a
}
func gpu(id string) Resource {
	return Resource{ID: id, Name: id, Kind: "llama", Model: "actual-" + id, BaseURL: "http://127.0.0.1:8080/" + id + "/v1"}
}
func localCall(a *Agent, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.localHTTP(w, r)
	return w
}

const chat = `{"model":"custom","messages":[{"role":"user","content":"test"}]}`

func setPool(a *Agent, strategy string) {
	a.cfg.Resources = []Resource{gpu("a"), gpu("b")}
	a.cfg.Pools = []Pool{{Name: "custom", Strategy: strategy, Members: []string{"a", "b"}}}
}
func TestOrderedFailoverAndModelRewrite(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	var tried []string
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var req struct{ Model string }
		json.NewDecoder(r.Body).Decode(&req)
		tried = append(tried, req.Model)
		if req.Model == "actual-a" {
			return respond(503, "loading"), nil
		}
		return respond(200, `{"choices":[]}`), nil
	})
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	if w.Code != 200 || strings.Join(tried, ",") != "actual-a,actual-b" {
		t.Fatalf("%d: %v", w.Code, tried)
	}
	if len(a.active) != 0 || len(a.history) != 1 || a.history[0].Status != "completed" {
		t.Fatal(a.status())
	}
}
func TestLeastBusySplitsConcurrentCalls(t *testing.T) {
	a := testAgent(t)
	setPool(a, "least_busy")
	first := make(chan struct{})
	release := make(chan struct{})
	var n atomic.Int32
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if n.Add(1) == 1 {
			if !strings.Contains(r.URL.Path, "/a/") {
				t.Error("tie order lost")
			}
			close(first)
			<-release
			return respond(200, "first"), nil
		}
		if !strings.Contains(r.URL.Path, "/b/") {
			t.Error("busy endpoint selected")
		}
		return respond(200, "second"), nil
	})
	done := make(chan struct{})
	go func() { defer close(done); localCall(a, "POST", "/v1/chat/completions", chat, "") }()
	<-first
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	close(release)
	<-done
	if w.Body.String() != "second" {
		t.Fatal(w.Body.String())
	}
}
func TestAmbiguousFailureNeverReplays(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	n := 0
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) { n++; return nil, errors.New("stream interrupted") })
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	if w.Code != 502 || n != 1 {
		t.Fatalf("status %d calls %d", w.Code, n)
	}
}
func TestPauseAndHTTPBoundaries(t *testing.T) {
	a := testAgent(t)
	if w := localCall(a, "GET", "/admin/status", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, origin := range []bool{false, true} {
		r := httptest.NewRequest("POST", "http://rebind.invalid/v1/chat/completions", strings.NewReader(chat))
		if origin {
			r.Host = "localhost"
			r.Header.Set("Origin", "https://outside.invalid")
		}
		w := httptest.NewRecorder()
		a.localHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	if w := localCall(a, "POST", "/admin/pause", `{"paused":true}`, a.admin); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := localCall(a, "POST", "/v1/chat/completions", chat, ""); w.Code != 503 {
		t.Fatal(w.Body.String())
	}
	var paused bool
	if e := readData(a.dir, "paused.json", &paused); e != nil || !paused {
		t.Fatal(e)
	}
	r := httptest.NewRequest("GET", "http://peer/admin/status", nil)
	r.Header.Set("Authorization", "Bearer "+a.admin)
	w := httptest.NewRecorder()
	a.peerHTTP(w, r)
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
func TestPeerAccessRequiresCurrentMembership(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	a.cfg.Contribute = true
	a.cfg.ControlURL = "https://control.test"
	a.ident = Identity{a.cfg.ControlURL, "device-key"}
	var grant bool
	var forwarded int
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var v map[string]string
		json.NewDecoder(r.Body).Decode(&v)
		if r.URL.Path != "/v1/access" || bearer(r) != "device-key" || v["token"] != "ticket" || v["resource_id"] != "a" {
			t.Fatal("incorrect verification")
		}
		if !grant {
			return respond(403, "{}"), nil
		}
		return respond(200, "{}"), nil
	})
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		forwarded++
		if bearer(r) != "" {
			t.Error("peer ticket leaked upstream")
		}
		return respond(200, "{}"), nil
	})
	call := func(body string) int {
		r := httptest.NewRequest("POST", "http://contributor/peer/a/v1/chat/completions", strings.NewReader(strings.Replace(body, `"model":"custom"`, `"model":"actual-a"`, 1)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer ticket")
		w := httptest.NewRecorder()
		a.peerHTTP(w, r)
		return w.Code
	}
	if call(chat) != 403 {
		t.Fatal("allowed stale member")
	}
	grant = true
	if call(chat) != 200 {
		t.Fatal("rejected valid ticket")
	}
	if call(`{"model":"a","messages":[],"image_url":"file:///tmp/x"}`) != 400 {
		t.Fatal("unsupported payload accepted")
	}
	grant = false
	if call(chat) != 403 || forwarded != 1 {
		t.Fatal("revocation failed")
	}
}
func TestRateReservationSerialAndPersistent(t *testing.T) {
	a := testAgent(t)
	r := gpu("limited")
	r.RPM = 2
	var pass atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if a.reserve(r, "") == nil {
				pass.Add(1)
			}
		}()
	}
	wg.Wait()
	if pass.Load() != 2 {
		t.Fatal(pass.Load())
	}
	var persisted map[string][]int64
	if e := readData(a.dir, "rate.json", &persisted); e != nil || len(persisted[r.ID]) != 2 {
		t.Fatal(persisted, e)
	}
	b, e := openAgent(a.dir)
	if e == nil {
		b.Close()
		t.Fatal("second process acquired rate ledger lock")
	}
}
func TestOpenRouterCreditGate(t *testing.T) {
	a := testAgent(t)
	r := Resource{Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", MonthlyUSD: 5, KeyEnv: "TEST_OR_KEY", Model: "test/model", RPM: 3}
	t.Setenv(r.KeyEnv, "key")
	var consumed int
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		consumed++
		if bearer(req) != "key" {
			t.Error("missing provider credential")
		}
		return respond(200, "{}"), nil
	})
	var body map[string]json.RawMessage
	json.Unmarshal([]byte(chat), &body)
	for _, v := range []struct {
		data string
		ok   bool
	}{
		{`{}`, false}, {`{"limit":10,"limit_remaining":1,"limit_reset":"monthly","include_byok_in_limit":true}`, false},
		{`{"limit":5,"limit_remaining":1,"limit_reset":"daily","include_byok_in_limit":true}`, false},
		{`{"limit":5,"limit_remaining":0,"limit_reset":null,"include_byok_in_limit":true}`, false},
		{`{"limit":5,"limit_remaining":1,"limit_reset":null,"include_byok_in_limit":false}`, true},
		{`{"limit":5,"limit_remaining":1,"limit_reset":null}`, true},
		{`{"limit":5,"limit_remaining":2,"limit_reset":"monthly","include_byok_in_limit":true}`, true}} {
		a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/v1/models/test/model/endpoints" {
				return respond(200, `{"data":{"id":"test/model","endpoints":[{"tag":"provider","context_length":8192,"pricing":{"prompt":"0.000001","completion":"0.000002","discount":0},"supported_parameters":["max_tokens"]}]}}`), nil
			}
			if req.URL.String() != "https://openrouter.ai/api/v1/key" || bearer(req) != "key" {
				t.Error("invalid cap lookup")
			}
			return respond(200, `{"data":`+v.data+"}"), nil
		})
		resp, _, _, e := a.attempt(context.Background(), body, candidate{Peer{Local: true, Model: r.Model}, r}, false)
		if resp != nil {
			resp.Body.Close()
		}
		if (e == nil) != v.ok {
			t.Fatalf("%s: %v", v.data, e)
		}
	}
	if consumed != 3 {
		t.Fatal("unguarded OpenRouter dispatch")
	}
}
func TestStatusHidesCredentialsAndFileModes(t *testing.T) {
	a := testAgent(t)
	a.snap.Resources = []Peer{{ID: "peer", Token: "secret-ticket", BaseURL: "https://private.test/peer/peer/v1"}}
	w := localCall(a, "GET", "/admin/status", "", a.admin)
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-ticket") || strings.Contains(w.Body.String(), "private.test") {
		t.Fatal(w.Body.String())
	}
	info, e := os.Stat(filepath.Join(a.dir, "admin.token"))
	if e != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal(info, e)
	}
}

type flushWriter struct {
	*httptest.ResponseRecorder
	chunk chan struct{}
	once  sync.Once
}

func (w *flushWriter) Flush() {
	w.ResponseRecorder.Flush()
	if strings.Contains(w.Body.String(), "data:") {
		w.once.Do(func() { close(w.chunk) })
	}
}
func TestSSEIsIncrementalAndCancels(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { testSSECancellation(t, false) })
	t.Run("private", func(t *testing.T) { testSSECancellation(t, true) })
}

func testSSECancellation(t *testing.T, private bool) {
	a := testAgent(t)
	a.cfg.PrivateOnly = private
	setPool(a, "ordered")
	done := make(chan struct{})
	client := a.client
	if private {
		a.client.Transport = unexpectedTransport(t)
		client = a.privateClient
	}
	client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		pr, pw := io.Pipe()
		go func() {
			defer close(done)
			fmt.Fprint(pw, "data: first\n\n")
			<-req.Context().Done()
			pw.CloseWithError(req.Context().Err())
		}()
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: pr}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := `{"model":"custom","stream":true,"messages":[{"role":"user","content":"test"}]}`
	req := httptest.NewRequest("POST", "http://127.0.0.1/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := &flushWriter{ResponseRecorder: httptest.NewRecorder(), chunk: make(chan struct{})}
	ended := make(chan struct{})
	go func() { defer close(ended); a.localHTTP(w, req) }()
	select {
	case <-w.chunk:
	case <-time.After(time.Second):
		t.Fatal("first event buffered")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upstream not cancelled")
	}
	<-ended
	if a.history[0].Status != "cancelled" {
		t.Fatal(a.history)
	}
	if a.occupancy[gpu("a").slotKey()] != 0 {
		t.Fatal("stream retained its slot after cancellation")
	}
}
func TestConservativeSpendSurvivesRestart(t *testing.T) {
	t.Setenv("RELAYPOOL_LISTEN", "")
	dir := t.TempDir()
	a, e := openAgent(dir)
	if e != nil {
		t.Fatal(e)
	}
	r := gpu("or-resource")
	r.MonthlyUSD = .010
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.reserveSpend(r, "same-key", 6000, keyCredit{remaining: 10000}); err == nil {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatal(accepted.Load())
	}
	a.Close()
	a, e = openAgent(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	if _, err := a.reserveSpend(r, "rotated", 5000, keyCredit{remaining: 10000}); err == nil {
		t.Fatal("key rotation bypassed resource ceiling")
	}
	r.ID = "second-resource"
	if _, err := a.reserveSpend(r, "same-key", 5000, keyCredit{remaining: 10000}); err == nil {
		t.Fatal("new resource bypassed key ceiling")
	}
	if _, err := a.reserveSpend(r, "same-key", 4000, keyCredit{remaining: 10000}); err != nil {
		t.Fatal("exact cap rejected")
	}
}
func TestQuotesRejectUnboundedBilling(t *testing.T) {
	o := offer{Tag: "example", Context: 8192, MaxOutput: 4096, Parameters: []string{"max_tokens"}, Pricing: map[string]json.RawMessage{"prompt": json.RawMessage(`"0.000001"`), "completion": json.RawMessage(`"0.000002"`)}}
	q, ok := quoteEndpoint(o, 1024, 0)
	if !ok || q.Amount != 8192+2048 {
		t.Fatalf("wrong upper bound: %+v", q)
	}
	o.Pricing["tiered"] = json.RawMessage(`[{"price":"1"}]`)
	if _, ok := quoteEndpoint(o, 1024, 0); ok {
		t.Fatal("accepted unknown tariff")
	}
	delete(o.Pricing, "tiered")
	o.Pricing["request"] = json.RawMessage(`"0.0001"`)
	if _, ok := quoteEndpoint(o, 1024, 0); ok {
		t.Fatal("accepted per-request surcharge")
	}
}
func TestRealisticProviderPriceShape(t *testing.T) {
	var o offer
	if e := json.Unmarshal([]byte(`{"tag":"deepinfra/fp8/flex","context_length":40960,"pricing":{"prompt":"0.000000064","completion":"0.000000224","discount":0},"max_completion_tokens":16384,"supported_parameters":["reasoning","max_tokens"]}`), &o); e != nil {
		t.Fatal(e)
	}
	q, ok := quoteEndpoint(o, 1024, 0)
	if !ok || q.Amount != 2851 {
		t.Fatalf("unexpected catalog quote %+v", q)
	}
	n, ok := price(json.RawMessage(`"0.00000000000100000001"`))
	if !ok || n != 2 {
		t.Fatalf("rounded price down: %d", n)
	}
}
