package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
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
		t.Fatalf("unexpected metadata lookup %s", r.URL.Path)
		return nil, nil
	})
	calls := 0
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var b map[string]json.RawMessage
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
			t.Fatal(e)
		}
		if b["provider"] != nil || b["plugins"] != nil || b["max_tokens"] != nil || string(b["tools"]) != declarations || string(b["model"]) != `"`+model+`"` {
			t.Fatal("wrong upstream request", b)
		}
		if calls == 1 {
			resp := respond(200, delta)
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		}
		if calls == 3 {
			if string(b["parallel_tool_calls"]) != "true" {
				t.Fatal("lost parallel tools")
			}
			return respond(400, `{"error":{"message":"upstream declined parallel tools"}}`), nil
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
	if code, response := send(first, `"auto"`, `,"parallel_tool_calls":true`); code != 400 || calls != 3 || !strings.Contains(response, "upstream declined") {
		t.Fatal("lost upstream tool error")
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

func TestOpenRouterReasoningEffort(t *testing.T) {
	a := testAgent(t)
	t.Setenv("TEST_REASONING_KEY", "test")
	a.cfg.Resources = []Resource{{ID: "or", Name: "OR", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: "deepseek/test", KeyEnv: "TEST_REASONING_KEY", RPM: 5, MonthlyUSD: 10}}
	a.jsonClient.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/v1/key" {
			return respond(200, `{"data":{"limit":10,"limit_remaining":10,"limit_reset":null}}`), nil
		}
		t.Fatalf("unexpected metadata lookup %s", r.URL.Path)
		return nil, nil
	})
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var b map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Fatal(err)
		}
		if b["provider"] != nil || string(b["reasoning"]) != `{"effort":"high"}` || b["reasoning_effort"] != nil {
			t.Fatal("wrong endpoint or reasoning parameter", b)
		}
		return respond(200, "{}"), nil
	})
	w := localCall(a, "POST", "/v1/chat/completions", `{"model":"deepseek/test","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"high"}`, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
