package main

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"strings"
	"testing"
)

func openAIResource(t *testing.T) Resource {
	t.Helper()
	t.Setenv("TEST_OPENAI_KEY", "test-project-key")
	return Resource{ID: "a", Name: "OpenAI", Kind: "openai_api", BaseURL: openAIBase, Model: "gpt-5", KeyEnv: "TEST_OPENAI_KEY"}
}

func TestOpenAISetup(t *testing.T) {
	a := testAgent(t)
	apply := func(args ...string) error {
		var f endpointFlags
		fs := flag.NewFlagSet("set", flag.ContinueOnError)
		f.bind(fs)
		if err := fs.Parse(args); err != nil {
			return err
		}
		return f.apply(context.Background(), fs, &a.cfg, false)
	}
	if apply("--openai", "--url", "https://example.org") == nil || apply("--openai", "--openrouter") == nil || apply("--openai", "--monthly-usd", "5") == nil {
		t.Fatal("allowed conflicting flags")
	}
	if err := apply("--openai", "--model", "gpt-5"); err != nil {
		t.Fatal(err)
	}
	r := a.cfg.Resources[0]
	if r.Name != "OpenAI" || r.Kind != "openai_api" || r.BaseURL != "https://api.openai.com/v1" || r.KeyEnv != "OPENAI_API_KEY" || r.privateEligible() || capacity(r.MaxConcurrent, r.Kind) != 4 {
		t.Fatal(r)
	}
	if err := a.cfg.validate(); err != nil {
		t.Fatal(err)
	}
	if err := apply("--openai", "--api-key-env", "PROJECT_KEY", "--model", "gpt-5", "--model", "gpt-5-mini", "--rpm", "7"); err != nil {
		t.Fatal(err)
	}
	if err := apply("--openai", "--max-concurrent", "2"); err != nil {
		t.Fatal(err)
	}
	updated := a.cfg.Resources[0]
	if len(a.cfg.Resources) != 1 || updated.ID != r.ID || updated.KeyEnv != "PROJECT_KEY" || updated.RPM != 7 || updated.MaxConcurrent != 2 || len(updated.Models) != 2 {
		t.Fatal(updated)
	}
	a.cfg.Resources[0].BaseURL = "https://example.org/v1"
	if a.cfg.validate() == nil {
		t.Fatal("accepted alternate host")
	}
	a.cfg.Resources[0] = r
	a.cfg.Resources[0].KeyEnv = ""
	if a.cfg.validate() == nil {
		t.Fatal("accepted missing key")
	}
	a.cfg.PrivateOnly = true
	if apply("--openai", "--model", "gpt-5") == nil {
		t.Fatal("private-only enrollment")
	}
}

func TestOpenAIAuthenticatedCatalog(t *testing.T) {
	a := testAgent(t)
	r := openAIResource(t)
	calls := 0
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "GET" || req.URL.String() != openAIBase+"/models" || bearer(req) != "test-project-key" {
			t.Fatal("wrong discovery request")
		}
		return respond(200, `{"data":[{"id":"gpt-5-mini"},{"id":"gpt-5"}]}`), nil
	})
	cat, err := discoverBackend(context.Background(), a.jsonClient, discoveryRequest{BaseURL: openAIBase, Key: "test-project-key"})
	if err != nil || len(cat.Models) != 2 {
		t.Fatal(err, cat)
	}
	if h := a.inspectModels(context.Background(), r, false); len(h.available) != 1 || h.available[0] != r.Model {
		t.Fatal(h)
	}
	t.Setenv(r.KeyEnv, "")
	if h := a.inspectModels(context.Background(), r, false); len(h.available) != 0 || calls != 2 {
		t.Fatal(h, calls)
	}
}

func TestOpenAINativeResponses(t *testing.T) {
	for _, stream := range []bool{false, true} {
		a := testAgent(t)
		a.cfg.Resources = []Resource{openAIResource(t)}
		wire := `{"id":"resp_123","status":"completed","usage":{"input_tokens":12,"output_tokens":7}}`
		if stream {
			wire = "event: response.output_text.delta\ndata: " + `{"type":"response.output_text.delta","delta":"ok"}` + "\n\nevent: response.completed\ndata: " + `{"type":"response.completed","response":` + wire + "}\n\n"
		}
		a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			var b fields
			if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
				t.Fatal(err)
			}
			if req.URL.String() != openAIBase+"/responses" || bearer(req) != "test-project-key" || b["model"] != "gpt-5" || b["previous_response_id"] != "resp_old" || b["stream_options"] != nil || b["messages"] != nil || object(array(b["tools"])[0])["type"] != "web_search" || b["store"] != false {
				t.Fatal("changed Responses request", b)
			}
			resp := respond(200, wire)
			if stream {
				resp.Header.Set("Content-Type", "text/event-stream")
			}
			return resp, nil
		})
		body := `{"model":"pool:auto:gpt-5","previous_response_id":"resp_old","input":"question","tools":[{"type":"web_search"}],"store":false,"stream":` + compactJSON(stream) + "}"
		w := localCall(a, "POST", "/v1/responses", body, "")
		if w.Code != 200 || w.Body.String() != wire {
			t.Fatal(w.Code, w.Body.String())
		}
		event := a.metrics.rows[0].Event
		if event.Status != "success" || event.Input == nil || *event.Input != 12 || event.Output == nil || *event.Output != 7 || (event.TTFT != nil) != stream || event.Cost != nil {
			t.Fatal(event)
		}
	}
}

func TestOpenAIFallback(t *testing.T) {
	a := testAgent(t)
	a.cfg.Resources = []Resource{openAIResource(t), gpu("z")}
	calls := 0
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var b fields
		if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if b["model"] != "actual-z" || b["messages"] == nil || bearer(req) != "" {
				t.Fatal("local should go first", b)
			}
			return respond(503, ""), nil
		}
		if req.URL.Path != "/v1/responses" || b["model"] != "gpt-5" || b["input"] != "hello" || b["messages"] != nil || bearer(req) != "test-project-key" {
			t.Fatal("lost original input", b)
		}
		return respond(200, `{"id":"resp_123"}`), nil
	})
	w := localCall(a, "POST", "/v1/responses", `{"model":"auto","input":"hello"}`, "")
	if w.Code != 200 || calls != 2 || w.Body.String() != `{"id":"resp_123"}` {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	a.cfg.PrivateOnly = true
	a.cfg.Resources = a.cfg.Resources[:1]
	if w := localCall(a, "POST", "/v1/responses", `{"model":"auto","input":"hello"}`, ""); w.Code != 503 || calls != 2 {
		t.Fatal("private mode used paid API")
	}
}

func TestOpenAISharedChat(t *testing.T) {
	host := contributor(t)
	r := openAIResource(t)
	r.RPM = 1
	host.cfg.Resources = []Resource{r}
	host.health[r.ID] = true
	advert := compactJSON(host.heartbeatLocked(true))
	if !strings.Contains(advert, "openai_api") || strings.Contains(advert, "test-project-key") || strings.Contains(advert, r.KeyEnv) || strings.Contains(advert, "api.openai.com") {
		t.Fatal("unexpected advertisement")
	}
	client := visionClient(t, host)
	client.snap.Resources[0].Kind = r.Kind
	client.snap.Resources[0].Model = r.Model
	calls := 0
	host.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var b fields
		if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if req.URL.String() != openAIBase+"/chat/completions" || bearer(req) != "test-project-key" || b["model"] != r.Model || b["reasoning_effort"] != "low" || b["max_completion_tokens"] != float64(128) || b["max_tokens"] != nil || len(array(b["tools"])) != 1 || !strings.Contains(compactJSON(b["messages"]), "image_url") {
			t.Fatal(b)
		}
		return respond(200, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`), nil
	})
	body := `{"model":"auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"}}]}],"reasoning_effort":"low","max_tokens":128,"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`
	if w := localCall(client, "POST", "/v1/chat/completions", body, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := localCall(client, "POST", "/v1/responses", `{"model":"auto","input":"hi","previous_response_id":"private"}`, ""); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := localCall(host, "POST", "/v1/chat/completions", body, ""); w.Code != 429 || calls != 1 {
		t.Fatal("missing rate limit", calls, w.Code)
	}
}

func TestOpenAIProviderErrors(t *testing.T) {
	a := testAgent(t)
	a.cfg.Resources = []Resource{openAIResource(t)}
	for _, status := range []int{401, 403, 429} {
		a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			if status == 429 {
				return respond(status, `{"error":{"code":"insufficient_quota"}}`), nil
			}
			return respond(status, `{"error":{"message":"invalid key test-project-key"}}`), nil
		})
		w := localCall(a, "POST", "/v1/responses", `{"model":"auto","input":"hello"}`, "")
		if w.Code != status || strings.Contains(w.Body.String(), "test-project-key") || (status == 429 && !strings.Contains(w.Body.String(), "insufficient_quota")) {
			t.Fatal(status, w.Code, w.Body.String())
		}
	}
}
