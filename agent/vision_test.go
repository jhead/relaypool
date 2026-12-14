package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const visionModel = "deepseek/deepseek-v4.1-flash-1017"

func visionHost(t *testing.T, imagePrice string) *Agent {
	t.Helper()
	host := contributor(t)
	t.Setenv("TEST_VISION_KEY", "provider-key")
	host.cfg.Resources = []Resource{{ID: "a", Kind: "openrouter", Name: "Cloud", BaseURL: "https://openrouter.ai/api/v1", Model: visionModel, KeyEnv: "TEST_VISION_KEY", RPM: 60, MonthlyUSD: 10}}
	auth := host.jsonClient.Transport
	host.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/access" {
			return auth.RoundTrip(req)
		}
		if req.URL.Host != "openrouter.ai" || bearer(req) != "provider-key" {
			t.Fatal("unexpected metadata request")
		}
		if req.URL.Path == "/api/v1/key" {
			return respond(200, `{"data":{"limit":10,"limit_remaining":10,"limit_reset":null}}`), nil
		}
		if req.URL.Path != "/api/v1/models/"+visionModel+"/endpoints" {
			t.Fatal(req.URL.Path)
		}
		// Even a stale text-only catalog must not override upstream behavior.
		return respond(200, `{"data":{"id":"`+visionModel+`","architecture":{"input_modalities":["text"]},"endpoints":[{"tag":"first","context_length":1000,"pricing":{"prompt":"0.000001","completion":"0"`+imagePrice+`},"supported_parameters":["max_tokens"]}]}}`), nil
	})
	return host
}

func visionClient(t *testing.T, host *Agent) *Agent {
	t.Helper()
	client := testAgent(t)
	client.cfg.ControlURL = "http://127.0.0.1:8088"
	client.seen = time.Now()
	client.snap = Snapshot{GrantMode: localGrantMode, Resources: []Peer{{ID: "a", Kind: "openrouter", Name: "Cloud", Model: visionModel, Token: "ticket", BaseURL: "http://127.0.0.1:8089/peer/a/v1", Online: true, TicketExpiresAt: time.Now().Unix() + 240}}}
	client.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if bearer(r) != "ticket" || r.URL.Path != "/peer/a/v1/chat/completions" {
			t.Fatal("wrong peer request")
		}
		w := httptest.NewRecorder()
		host.peerHTTP(w, r)
		return w.Result(), nil
	})
	return client
}

func TestVisionOpenRouterRelay(t *testing.T) {
	host := visionHost(t, `,"image":"0.0125"`)
	client := visionClient(t, host)
	const inline = "data:image/png;base64,YWJj"
	const link = "https://example.invalid/p.png"
	const providerError = `{"error":{"code":404,"message":"No endpoints found that support image input"}}`
	calls := 0
	host.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if bearer(r) != "provider-key" || r.URL.String() != "https://openrouter.ai/api/v1/chat/completions" {
			t.Fatal("unexpected fetch or missing provider key")
		}
		var body fields
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		parts := array(object(array(body["messages"])[0])["content"])
		if body["model"] != visionModel || len(parts) != 3 || object(parts[0])["text"] != "compare" || object(object(parts[1])["image_url"])["url"] != inline || object(object(parts[2])["image_url"])["url"] != link {
			t.Fatal("changed image order or data")
		}
		if calls < 3 && object(object(parts[2])["image_url"])["detail"] != "high" {
			t.Fatal("lost detail")
		}
		if object(object(body["provider"])["max_price"])["image"] != 0.0125 {
			t.Fatal("incorrect per-image price cap")
		}
		if _, held := host.spend.totals("resource-a", time.Now()); held != 26000 {
			t.Fatalf("incorrect image hold %d", held)
		}
		if calls == 4 {
			return respond(404, providerError), nil
		}
		return respond(200, `{"choices":[{"message":{"content":"answer"},"finish_reason":"stop"}],"usage":{"cost":0.0251}}`), nil
	})
	chat := `{"model":"pool:auto:` + visionModel + `","messages":[{"role":"user","content":[{"type":"text","text":"compare"},{"type":"image_url","image_url":{"url":"` + inline + `"}},{"type":"image_url","image_url":{"url":"` + link + `","detail":"high"}}]}]}`
	for _, tc := range []struct {
		agent      *Agent
		path, body string
	}{
		{client, "/v1/chat/completions", chat},
		{host, "/v1/responses", `{"model":"` + visionModel + `","input":[{"role":"user","content":[{"type":"input_text","text":"compare"},{"type":"input_image","image_url":"` + inline + `"},{"type":"input_image","image_url":"` + link + `","detail":"high"}]}]}`},
		{client, "/v1/messages", `{"model":"auto","messages":[{"role":"user","content":[{"type":"text","text":"compare"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"YWJj"}},{"type":"image","source":{"type":"url","url":"` + link + `"}}]}]}`},
	} {
		w := localCall(tc.agent, "POST", tc.path, tc.body, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "answer") {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	w := localCall(client, "POST", "/v1/chat/completions", chat, "")
	if w.Code != 404 || strings.TrimSpace(w.Body.String()) != providerError || calls != 4 {
		t.Fatal("missing OpenRouter error", w.Code, w.Body.String())
	}
	if paid, held := host.spend.totals("resource-a", time.Now()); paid != 75300 || held != 0 {
		t.Fatal(paid, held)
	}
}

func TestVisionStreamAndLargeInlineImage(t *testing.T) {
	host := visionHost(t, "")
	data := strings.Repeat("AAAA", 530000)
	host.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var body fields
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		msg := object(array(body["messages"])[0])
		image := object(object(array(msg["content"])[0])["image_url"])
		if image["url"] != "data:image/png;base64,"+data || msg["tool_call_id"] != "shot" {
			t.Fatal("lost screenshot")
		}
		out := respond(200, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}],\"usage\":{\"cost\":0.0002}}\n\ndata: [DONE]\n\n")
		out.Header.Set("Content-Type", "text/event-stream")
		return out, nil
	})
	w := localCall(host, "POST", "/v1/responses", `{"model":"auto","stream":true,"input":[{"type":"function_call_output","call_id":"shot","output":[{"type":"input_image","image_url":"data:image/png;base64,`+data+`"}]}]}`, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "response.completed") {
		t.Fatal(w.Code, w.Body.Len())
	}
	if paid, held := host.spend.totals("resource-a", time.Now()); paid != 200 || held != 0 {
		t.Fatal(paid, held)
	}
}

func TestImageSharedBoundaryAndBudget(t *testing.T) {
	host := visionHost(t, `,"image":"5"`)
	client := visionClient(t, host)
	host.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected dispatch"); return nil, nil })
	body := `{"model":"auto","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a"}},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,AA=="}}]}]}`
	if w := localCall(client, "POST", "/v1/chat/completions", body, ""); w.Code != 429 || w.Header().Get("X-RelayPool-Reason") != "budget" {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, src := range []string{"file:///tmp/fixture", "data:application/pdf;base64,YWJj", "/local/path"} {
		if w := localCall(client, "POST", "/v1/chat/completions", strings.Replace(body, "https://example.invalid/a", src, 1), ""); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	// A stale directory entry may claim OpenRouter after the host switches backends.
	host.cfg.Resources = []Resource{gpu("a")}
	host.cfg.Resources[0].Model = visionModel
	if w := localCall(client, "POST", "/v1/chat/completions", body, ""); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
