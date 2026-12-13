package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func chatWith(model string) string {
	body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{{"role": "user", "content": "hi"}}})
	return string(body)
}
func TestModelSelectionHealthHeartbeatAndRouting(t *testing.T) {
	a := testAgent(t)
	r := gpu("machine")
	r.Model = "missing"
	r.Models = []string{"missing", "provider/mid", "auto", "pool:custom:a:b"}
	a.cfg.Resources = []Resource{r}
	a.cfg.Pools = []Pool{{Name: "custom", Members: []string{"machine"}}}
	a.cfg.ControlURL = "https://control.test"
	a.ident = Identity{a.cfg.ControlURL, "device"}
	a.cfg.Contribute = true
	a.cfg.AdvertiseURL = "https://peer.test"
	probes := 0
	var advertised []Peer
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/machine/v1/models":
			probes++
			return respond(200, `{"data":[{"id":"auto"},{"id":"ignored"},{"id":"pool:custom:a:b"},{"id":"provider/mid"}]}`), nil
		case "/v1/heartbeat":
			var body struct {
				Resources []Peer `json:"resources"`
			}
			json.NewDecoder(req.Body).Decode(&body)
			advertised = body.Resources
			return respond(200, "{}"), nil
		case "/v1/snapshot":
			return respond(200, `{"team":{"id":"team"},"resources":[]}`), nil
		default:
			t.Fatal(req.URL)
			return nil, nil
		}
	})
	a.syncOnce()
	want := []string{"provider/mid", "auto", "pool:custom:a:b"}
	if probes != 1 || len(advertised) != 1 || advertised[0].Model != want[0] || !slices.Equal(advertised[0].Models, want) {
		t.Fatal(probes, advertised)
	}
	peers := a.status()["resources"].([]Peer)
	if !peers[0].Online || !slices.Equal(peers[0].Models, want) || peers[0].Detail != "3 of 4 selected models are available" {
		t.Fatal(peers)
	}
	var actual string
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		var b struct{ Model string }
		json.NewDecoder(req.Body).Decode(&b)
		actual = b.Model
		return respond(200, "{}"), nil
	})
	for _, check := range []struct{ selector, expect string }{{"auto", "provider/mid"}, {"custom", "provider/mid"}, {"provider/mid", "provider/mid"}, {"pool:auto:auto", "auto"}, {"pool:custom:pool:custom:a:b", "pool:custom:a:b"}} {
		actual = ""
		w := localCall(a, "POST", "/v1/chat/completions", chatWith(check.selector), "")
		if w.Code != 200 || actual != check.expect {
			t.Fatalf("%s -> %d %s, model %q", check.selector, w.Code, w.Body.String(), actual)
		}
	}
	for _, bad := range []string{"missing", "ignored", "pool:no-such-pool:auto"} {
		actual = ""
		w := localCall(a, "POST", "/v1/chat/completions", chatWith(bad), "")
		if w.Code == 200 || actual != "" {
			t.Fatal("routed unavailable model", bad)
		}
	}
	w := localCall(a, "GET", "/v1/models", "", "")
	var entries struct{ Data []struct{ ID string } }
	json.Unmarshal(w.Body.Bytes(), &entries)
	var ids []string
	for _, entry := range entries.Data {
		ids = append(ids, entry.ID)
	}
	for _, id := range []string{"auto", "custom", "provider/mid", "pool:auto:auto", "pool:auto:pool:custom:a:b"} {
		if !slices.Contains(ids, id) {
			t.Fatal(ids)
		}
	}
	if slices.Contains(ids, "missing") || slices.Contains(ids, "ignored") {
		t.Fatal(ids)
	}
}
func TestExactModelRespectsPoolAndSharedSlots(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	a.cfg.Resources[0].Models = []string{"actual-a", "shared"}
	a.cfg.Resources[1].Models = []string{"actual-b", "shared"}
	a.cfg.Pools = append(a.cfg.Pools, Pool{Name: "first", Members: []string{"a"}})
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan int)
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/a/") {
			close(started)
			<-release
		}
		return respond(200, req.URL.Path), nil
	})
	go func() { done <- localCall(a, "POST", "/v1/chat/completions", chatWith("pool:first:actual-a"), "").Code }()
	<-started
	w := localCall(a, "POST", "/v1/chat/completions", chatWith("pool:first:shared"), "")
	if w.Code != 429 {
		t.Fatal("model bypassed resource capacity", w.Code)
	}
	w = localCall(a, "POST", "/v1/chat/completions", chatWith("shared"), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/b/") {
		t.Fatal("cross-resource exact spillover failed", w.Code)
	}
	w = localCall(a, "POST", "/v1/chat/completions", chatWith("pool:first:actual-b"), "")
	if w.Code != 404 {
		t.Fatal("escaped pool", w.Code)
	}
	close(release)
	if <-done != 200 {
		t.Fatal("first call failed")
	}
}
func TestContributorRejectsUnselectedModel(t *testing.T) {
	a := contributor(t)
	a.cfg.Resources[0].Models = []string{"actual-a", "alternate"}
	upstream := ""
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var b struct{ Model string }
		json.NewDecoder(r.Body).Decode(&b)
		upstream = b.Model
		return respond(200, "{}"), nil
	})
	for _, check := range []struct {
		id     string
		status int
	}{{"alternate", 200}, {"ALTERNATE", 404}, {"actual-b", 404}, {"pool:auto:actual-a", 404}, {"auto", 404}} {
		upstream = ""
		w := httptest.NewRecorder()
		peerCall(a, w, context.Background(), chatWith(check.id))
		if w.Code != check.status || check.status == 200 && upstream != check.id || check.status != 200 && upstream != "" {
			t.Fatal(check, w.Code, upstream)
		}
	}
}
func TestOpenRouterQuotesAndRecordsChosenModel(t *testing.T) {
	a := testAgent(t)
	t.Setenv("RELAYPOOL_TEST_MULTI", "secret")
	a.cfg.Resources = []Resource{{ID: "or", Name: "OR", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: "qwen/small", Models: []string{"qwen/small", "qwen/large"}, KeyEnv: "RELAYPOOL_TEST_MULTI", RPM: 10, MonthlyUSD: 1}}
	var priced bool
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/v1/key":
			return respond(200, `{"data":{"limit":1,"limit_remaining":1,"limit_reset":"monthly","include_byok_in_limit":false}}`), nil
		case "/api/v1/models/qwen/large/endpoints":
			priced = true
			return respond(200, `{"data":{"id":"qwen/large","endpoints":[{"tag":"provider","context_length":8192,"pricing":{"prompt":"0.000001","completion":"0.000002"},"supported_parameters":["max_tokens"]}]}}`), nil
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	})
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		var b struct{ Model string }
		json.NewDecoder(req.Body).Decode(&b)
		if b.Model != "qwen/large" || !priced {
			t.Fatal("backend model did not match pricing")
		}
		return respond(200, `{"choices":[]}`), nil
	})
	w := localCall(a, "POST", "/v1/chat/completions", chatWith("Qwen/LARGE"), "")
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	a.metrics.mu.Lock()
	defer a.metrics.mu.Unlock()
	last := a.metrics.rows[len(a.metrics.rows)-1].Event
	if last.Model != "qwen/large" || last.Pool != "auto" || last.Resource != "OR" {
		t.Fatal(last)
	}
}
func TestEnrollmentUpdatesStableResourceAndPreservesSelection(t *testing.T) {
	c := defaults()
	r := gpu("existing")
	c.Resources = []Resource{r}
	c.Pools = []Pool{{Name: "local", Members: []string{"existing"}}}
	calls := 0
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return respond(200, `{"data":[{"id":"two"},{"id":"one"}]}`), nil
	})}
	opts := endpointEnrollment{Base: r.BaseURL, Models: []string{"two", "two", "one"}}
	for i := 0; i < 2; i++ {
		if err := opts.configure(context.Background(), client, &c); err != nil {
			t.Fatal(err)
		}
	}
	opts.Models = nil
	if err := opts.configure(context.Background(), client, &c); err != nil || calls != 0 || len(c.Resources) != 1 || c.Resources[0].ID != r.ID || c.Resources[0].Model != "two" || !slices.Equal(c.Resources[0].Models, []string{"two", "one"}) || c.Pools[0].Members[0] != r.ID {
		t.Fatal(err, c, calls)
	}
	opts.All = true
	if err := opts.configure(context.Background(), client, &c); err != nil || calls != 1 || c.Resources[0].Model != "one" {
		t.Fatal(err, calls, c)
	}
	legacy := defaults()
	legacy.Resources = []Resource{r}
	legacy = legacy.normalized()
	if err := legacy.validate(); err != nil || !slices.Equal(legacy.Resources[0].Models, []string{r.Model}) {
		t.Fatal(legacy, err)
	}
}

func TestCaseVariantConcurrentRouting(t *testing.T) {
	const upper, lower = "Qwen4-35B-A3B", "qwen4-35b-a3b"
	a := testAgent(t)
	setPool(a, "least_busy")
	a.cfg.Resources[0].Model = upper
	a.cfg.Resources[1].Model = lower
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		var b struct{ Model string }
		if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
			return nil, err
		}
		if strings.Contains(req.URL.Path, "/a/") {
			if b.Model != upper {
				t.Errorf("first backend received %q", b.Model)
			}
			close(started)
			<-release
		} else if b.Model != lower {
			t.Errorf("second backend received %q", b.Model)
		}
		return respond(200, req.URL.Path), nil
	})
	go func() {
		defer close(done)
		if w := localCall(a, "POST", "/v1/chat/completions", chatWith(upper), ""); w.Code != 200 {
			t.Errorf("first request: HTTP %d", w.Code)
		}
	}()
	defer func() { close(release); <-done }()
	select {
	case <-started:
	case <-done:
		t.Fatal("first request ended early")
	}
	second := localCall(a, "POST", "/v1/chat/completions", chatWith(upper), "")
	if second.Code != 200 || !strings.Contains(second.Body.String(), "/b/") {
		t.Fatalf("spillover: HTTP %d, %s", second.Code, second.Body.String())
	}
}

func TestCaseVariantDisambiguation(t *testing.T) {
	ids := []string{"Qwen", "qwen", "provider/Model-Q4", "κ"}
	for input, want := range map[string]string{
		"Qwen": "Qwen", "qwen": "qwen", "QWEN": "", "Provider/MODEL-Q4": "provider/Model-Q4",
		"provider/Model-Q8": "", "provider/ModelQ4": "", "Model-Q4": "", "Κ": "",
	} {
		if got := resolveModelID(ids, input); got != want {
			t.Errorf("%q resolved to %q, want %q", input, got, want)
		}
	}
}
