package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCatalogLoopbackOnlyAndAmbiguity(t *testing.T) {
	a := testAgent(t)
	t.Setenv("CATALOG_KEY", "never-send")
	a.cfg.Resources = []Resource{
		{BaseURL: "http://localhost:11434/v1", KeyEnv: "CATALOG_KEY"},
		{BaseURL: "http://127.0.0.1:18082/v1", Name: "custom"},
		{BaseURL: "https://remote.example/v1"},
		{BaseURL: "http://100.64.0.2:7777/v1"},
	}
	var calls atomic.Int32
	a.privateJSONClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Hostname() != "127.0.0.1" || r.Header.Get("Authorization") != "" || r.URL.Path != "/v1/models" || r.Method != "GET" {
			t.Errorf("unexpected probe %v", r.URL)
		}
		switch r.URL.Port() {
		case "11434":
			return respond(200, `{"data":[{"id":"chat:7b"}]}`), nil
		case "1234":
			return respond(200, `{"message":"hello"}`), nil
		case "8080":
			return respond(403, `{}`), nil
		case "18082":
			return respond(200, `{"data":[{"id":"two"},{"id":"one"}]}`), nil
		default:
			t.Errorf("unexpected probe %v", r.URL)
			return respond(500, ""), nil
		}
	})
	if w := localCall(a, "GET", "/admin/discover", "", ""); w.Code != 401 || calls.Load() != 0 {
		t.Fatal("admin required")
	}
	w := localCall(a, "GET", "/admin/discover", "", a.admin)
	var items []localEndpoint
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || len(items) != 4 || calls.Load() != 4 {
		t.Fatal(err, w.Body.String())
	}
	if !items[0].Configured || !items[0].Detected || items[1].Detected || items[2].Detected || !items[3].Configured || items[3].Name != "custom" {
		t.Fatal(items)
	}
	if _, err := detectOne(items); err == nil {
		t.Fatal("ambiguous detection")
	}
	if _, err := detectOne(items[1:3]); err == nil {
		t.Fatal("absent catalog")
	}
	p, err := detectOne(items[1:])
	if err != nil || !slices.Equal(p.Models, []string{"one", "two"}) {
		t.Fatal(err, p)
	}
}

func TestGenericChatAndHealth(t *testing.T) {
	a := testAgent(t)
	t.Setenv("BACKEND_TOKEN", "example")
	r := Resource{Kind: "openai", ID: "api", Name: "Service", BaseURL: "https://host.example/inference/openai/chat/completions/", Model: "example/chat", KeyEnv: "BACKEND_TOKEN"}
	a.cfg.Resources = []Resource{r}
	a.cfg = a.cfg.normalized()
	if err := a.cfg.validate(); err != nil {
		t.Fatal(err)
	}
	r = a.cfg.Resources[0]
	if r.BaseURL != "https://host.example/inference/openai" || r.privateEligible() {
		t.Fatal(r)
	}
	code := 404
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bearer example" || req.URL.Path != "/inference/openai/models" {
			t.Error("wrong catalog request")
		}
		return respond(code, `{}`), nil
	})
	for _, code = range []int{401, 403, 429, 500, 200, 405, 404} {
		a.syncOnce()
		if a.health[r.ID] != (code == 404 || code == 405) {
			t.Fatal(code, a.health)
		}
	}
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "Bearer example" || req.URL.Path != "/inference/openai/chat/completions" {
			t.Error("wrong chat request")
		}
		var payload struct{ Model string }
		if json.NewDecoder(req.Body).Decode(&payload) != nil || payload.Model != r.Model {
			t.Error("model rewrite")
		}
		return respond(200, `{"choices":[]}`), nil
	})
	if w := localCall(a, "POST", "/v1/chat/completions", strings.Replace(chat, "custom", "auto", 1), ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r.BaseURL = "http://127.0.0.1:1234/v1"
	if !r.privateEligible() {
		t.Fatal("loopback unavailable in private mode")
	}
	for _, base := range []string{"https://OpenRouter.ai./api/v1", "https://openrouter.ai/api/v1", "http://remote.example/v1", "https://user:pass@example.com/v1", "https://api.example/v1?token=bad"} {
		a.cfg.Resources[0].BaseURL = base
		if a.cfg.normalized().validate() == nil {
			t.Fatal("accepted", base)
		}
	}
}

func TestRunningCLIManagement(t *testing.T) {
	a := testAgent(t)
	server := httptest.NewServer(http.HandlerFunc(a.localHTTP))
	defer server.Close()
	t.Setenv("RELAYPOOL_HOME", a.dir)
	t.Setenv("RELAYPOOL_LISTEN", strings.TrimPrefix(server.URL, "http://"))
	run := func(line string) {
		t.Helper()
		if err := execute(strings.Fields(line)); err != nil {
			t.Fatal(line, err)
		}
	}
	reject := func(line string) {
		t.Helper()
		if err := execute(strings.Fields(line)); err == nil {
			t.Fatal("accepted", line)
		}
	}
	run("resource set --engine ollama --model chat:7b --model coder --rpm 10")
	id := a.cfg.Resources[0].ID
	run("pool set daily ordered " + id)
	run("resource set --url http://localhost:11434 --max-concurrent 2")
	if len(a.cfg.Resources) != 1 || a.cfg.Resources[0].ID != id || a.cfg.Resources[0].MaxConcurrent != 2 || a.cfg.Resources[0].RPM != 10 || len(a.cfg.Resources[0].Models) != 2 {
		t.Fatal(a.cfg)
	}
	reject("resource remove " + id)
	reject("resource set --detect --api-key-env KEY")
	reject("resource set --url https://openrouter.ai/api/v1 --model vendor/chat")
	reject("resource set --openrouter --model vendor/chat")
	run("resource set --openrouter --model vendor/chat --api-key-env KEY --monthly-usd 7 --rpm 4")
	if r := a.cfg.Resources[1]; r.Kind != "openrouter" || r.MonthlyUSD != 7 || r.RPM != 4 {
		t.Fatal(r)
	}
	run("pool remove daily")
	run("resource remove " + id)
	run("analytics --scope local --hours 1 --model chat:7b")
	reject("analytics --scope team --role contributor")
	c := a.cfg
	c.ShareAnalytics = true
	if err := saveData(a.dir, "test.json", c); err != nil {
		t.Fatal(err)
	}
	if err := execute([]string{"config", "apply", a.dir + "/test.json"}); err != nil || !a.cfg.ShareAnalytics {
		t.Fatal(err)
	}
}
