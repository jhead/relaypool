package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSharedReasoningEffort(t *testing.T) {
	messages := json.RawMessage(`[{"role":"user","content":"hi"}]`)
	for _, value := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		body := map[string]json.RawMessage{"messages": messages, "reasoning_effort": json.RawMessage(`"` + value + `"`)}
		if err := validateSharedChat(body); err != nil {
			t.Errorf("%s: %v", value, err)
		}
	}
	for _, value := range []string{`""`, `"HIGH"`, `"invalid"`, `true`, `1`, `["low"]`, `{"effort":"high"}`} {
		body := map[string]json.RawMessage{"messages": messages, "reasoning_effort": json.RawMessage(value)}
		if err := validateSharedChat(body); err == nil {
			t.Errorf("accepted invalid effort %s", value)
		}
	}
}

func TestOpenRouterFunctionConversation(t *testing.T) {
	const model = "deepseek/deepseek-v4.1-flash-1017"
	const declarations = `[{"type":"function","function":{"name":"lookup","description":"Look up a label","parameters":{"type":"object","properties":{"label":{"type":"string"}},"required":["label"]},"strict":true}}]`
	const history = `{"role":"assistant","content":null,"reasoning_content":"Use lookup.","tool_calls":[{"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":[{"type":"text","text":"fixture-result"}]}`
	const delta = `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n"
	a := testAgent(t)
	t.Setenv("TEST_TOOLS_KEY", "test")
	a.cfg.Resources = []Resource{{ID: "or", Name: "OpenRouter", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: model, KeyEnv: "TEST_TOOLS_KEY", RPM: 5, MonthlyUSD: 10}}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/key" {
			return respond(200, `{"data":{"limit":10,"limit_remaining":10,"limit_reset":null}}`), nil
		}
		return respond(200, `{"data":{"id":"`+model+`","endpoints":[{"tag":"plain","context_length":100,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["max_tokens"]},{"tag":"functions","context_length":100,"pricing":{"prompt":"0.000001","completion":"0.000001"},"supported_parameters":["tools","tool_choice","max_tokens"]}]}}`), nil
	})
	calls := 0
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var b map[string]json.RawMessage
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(string(b["provider"]), `"only":["functions"]`) || string(b["tools"]) != declarations || string(b["model"]) != `"`+model+`"` {
			t.Fatal("wrong upstream request", b)
		}
		if calls == 1 {
			resp := respond(200, delta)
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		}
		if !strings.Contains(string(b["messages"]), history) {
			t.Fatal("tool history changed", string(b["messages"]))
		}
		return respond(200, `{"choices":[{"message":{"role":"assistant","content":"all done"}}]}`), nil
	})
	first := `{"role":"user","content":[{"type":"text","text":"Look it up"}]}`
	send := func(messages, choice, extra string) (int, string) {
		w := localCall(a, "POST", "/v1/chat/completions", `{"model":"pool:auto:`+model+`","messages":[`+messages+`],"tools":`+declarations+`,"tool_choice":`+choice+extra+`}`, "")
		return w.Code, w.Body.String()
	}
	if code, body := send(first, `{"type":"function","function":{"name":"lookup"}}`, `,"stream":true`); code != 200 || body != delta {
		t.Fatal(code, body)
	}
	if code, body := send(first+","+history, `"auto"`, ""); code != 200 || !strings.Contains(body, "all done") {
		t.Fatal(code, body)
	}
	if code, _ := send(first, `"auto"`, `,"parallel_tool_calls":true`); code == 200 || calls != 2 {
		t.Fatal("selected unsupported endpoint")
	}
}

func TestSharedChatRejectsHostedToolsAndMedia(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search"}]}`,
		`{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"mcp","server_url":"https://example.test"}]}`,
		`{"messages":[{"role":"user","content":"hi"}],"tool_choice":{"type":"web_search"}}`,
		`{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"properties":{"x":{"$ref":"https://example.test/schema"}}}}}]}`,
		`{"messages":[{"role":"tool","tool_call_id":"c1","content":[{"type":"image_url","image_url":{"url":"file:///tmp/fixture"}}]}]}`,
		`{"messages":[{"role":"user","content":"hi"}],"plugins":[{"id":"web"}]}`,
		`{"messages":[{"role":"user","content":"hi"}],"reasoning":{"effort":"high","max_tokens":900000}}`,
		`{"messages":[{"role":"user","content":"hi"}],"chat_template_kwargs":{"enable_thinking":true}}`,
	} {
		var b map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		if err := validateSharedChat(b); err == nil {
			t.Fatal("unexpectedly accepted", body)
		}
	}
}

func TestOpenRouterToolOutputLimits(t *testing.T) {
	const model = "deepseek/test"
	a := testAgent(t)
	t.Setenv("TEST_TOOLS_KEY", "test")
	a.cfg.Resources = []Resource{{ID: "or", Name: "OR", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: model, KeyEnv: "TEST_TOOLS_KEY", RPM: 10, MonthlyUSD: 10}}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/key" {
			return respond(200, `{"data":{"limit":10,"limit_remaining":10,"limit_reset":null}}`), nil
		}
		return respond(200, `{"data":{"id":"deepseek/test","endpoints":[{"tag":"small","context_length":131072,"max_completion_tokens":4096,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["tools","max_tokens"]},{"tag":"big","context_length":131072,"max_completion_tokens":65536,"pricing":{"prompt":"0.000001","completion":"0.00001"},"supported_parameters":["tools","max_tokens"]}]}}`), nil
	})
	sent := 0
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		sent++
		var b map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if string(b["max_tokens"]) != "32768" || !strings.Contains(string(b["provider"]), `"only":["big"]`) {
			t.Fatal("wrong limit or provider")
		}
		return respond(200, "{}"), nil
	})
	for _, tc := range []struct {
		fields string
		status int
		msg    string
	}{
		{`"max_completion_tokens":32768`, 200, ""}, {`"max_tokens":32768`, 200, ""},
		{`"max_tokens":65537`, 400, "65536"}, {`"max_tokens":0`, 400, "positive integer"},
		{`"max_tokens":12,"max_completion_tokens":12`, 400, "only one"},
	} {
		w := localCall(a, "POST", "/v1/chat/completions", `{"model":"deepseek/test","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"lookup"}}],`+tc.fields+`}`, "")
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.msg) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if sent != 2 {
		t.Fatal(sent)
	}
	if got := a.spend[time.Now().UTC().Format("2006-01-02")]["resource-or"]; got != 2*(131072+32768*10) {
		t.Fatalf("incorrect reservation %d", got)
	}
}

func TestOpenRouterReasoningEffort(t *testing.T) {
	a := testAgent(t)
	t.Setenv("TEST_REASONING_KEY", "test")
	a.cfg.Resources = []Resource{{ID: "or", Name: "OR", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: "deepseek/test", KeyEnv: "TEST_REASONING_KEY", RPM: 5, MonthlyUSD: 10}}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/key" {
			return respond(200, `{"data":{"limit":10,"limit_remaining":10,"limit_reset":null}}`), nil
		}
		return respond(200, `{"data":{"id":"deepseek/test","endpoints":[{"tag":"plain","context_length":512,"pricing":{"prompt":"0","completion":"0"},"supported_parameters":["max_tokens"]},{"tag":"thinking","context_length":512,"pricing":{"prompt":"0.001","completion":"0.001"},"supported_parameters":["max_tokens","reasoning"]}]}}`), nil
	})
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var b map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b["provider"]), `"only":["thinking"]`) || string(b["reasoning"]) != `{"effort":"high"}` || b["reasoning_effort"] != nil {
			t.Fatal("wrong endpoint or reasoning parameter", b)
		}
		return respond(200, "{}"), nil
	})
	w := localCall(a, "POST", "/v1/chat/completions", `{"model":"deepseek/test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
