package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestClientAdapters(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/messages"} {
		t.Run(path, func(t *testing.T) {
			a := testAgent(t)
			setPool(a, "ordered")
			input := `{"model":"custom","instructions":"rules","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]},{"type":"function_call","call_id":"c1","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":"42"}],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`
			done, delta := "response.completed", "response.function_call_arguments.delta"
			if path == "/v1/messages" {
				input = `{"model":"custom","max_tokens":55,"system":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":[{"type":"tool_use","name":"lookup","id":"c1","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"42"}]}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`
				done, delta = "message_stop", "input_json_delta"
			}
			a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/a/v1/chat/completions" || r.Header.Get("Authorization") != "" {
					t.Fatal(r.URL)
				}
				var b map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&b) != nil || validateSharedChat(b) != nil || !strings.Contains(string(b["messages"]), `"tool_call_id":"c1"`) || !strings.Contains(string(b["tools"]), "lookup") {
					t.Fatal("invalid converted request")
				}
				if string(b["stream"]) != "true" {
					return respond(200, `{"choices":[{"message":{"content":"answer","tool_calls":[{"id":"c2","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":7,"completion_tokens":2}}`), nil
				}
				out := respond(200, `data: {"choices":[{"delta":{"content":"answer"}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","function":{"name":"lookup","arguments":"{"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}

data: {"usage":{"prompt_tokens":7,"completion_tokens":2},"choices":[]}

data: [DONE]

`)
				out.Header.Set("Content-Type", "text/event-stream")
				return out, nil
			})
			for _, stream := range []bool{false, true} {
				body := input
				if stream {
					body = strings.Replace(input, `{"model"`, `{"stream":true,"model"`, 1)
				}
				w := localCall(a, "POST", path, body, "")
				text := w.Body.String()
				if w.Code != 200 || !strings.Contains(text, "answer") || !strings.Contains(text, "lookup") || !strings.Contains(text, `"input_tokens":7`) || !strings.Contains(text, "c2") {
					t.Fatal(w.Code, text)
				}
				if stream {
					if !strings.Contains(text, done) || !strings.Contains(text, delta) {
						t.Fatal(text)
					}
				} else if !json.Valid(w.Body.Bytes()) {
					t.Fatal(text)
				}
			}
			pauseRequest(t, a, `{"paused":true}`)
			if w := localCall(a, "POST", path, input, ""); w.Code != 503 {
				t.Fatal(w.Code)
			}
			t.Setenv("RELAYPOOL_API_KEY", "test-key")
			if w := localCall(a, "POST", path, input, ""); w.Code != 401 {
				t.Fatal(w.Code)
			}
		})
	}
}
func TestAdapterRejectsUnsupportedInputAndBrokenStream(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	for _, body := range []string{
		`{"model":"auto","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.org"}]}]}`,
		`{"model":"auto","input":"hello","previous_response_id":"unknown"}`,
	} {
		if w := localCall(a, "POST", "/v1/responses", body, ""); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	a.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
		out := respond(200, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		out.Header.Set("Content-Type", "text/event-stream")
		return out, nil
	})
	w := localCall(a, "POST", "/v1/responses", `{"model":"auto","input":"hello","stream":true}`, "")
	if strings.Contains(w.Body.String(), "response.completed") || !strings.Contains(w.Body.String(), "response.failed") {
		t.Fatal(w.Body.String())
	}
}
