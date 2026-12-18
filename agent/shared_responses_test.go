package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func responsePeerCall(host *Agent, req *http.Request) *http.Response {
	w := httptest.NewRecorder()
	host.peerHTTP(w, req)
	return w.Result()
}

func TestOpenAISharedResponsesReasoningRoundTrip(t *testing.T) {
	host := contributor(t)
	resource := openAIResource(t)
	host.cfg.Resources = []Resource{resource}
	client := visionClient(t, host)
	client.snap.Resources[0].Kind = resource.Kind
	client.snap.Resources[0].Model = resource.Model
	client.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/peer/a/v1/responses" || bearer(req) != "ticket" {
			t.Fatalf("expected native Responses with peer ticket, got %s", req.URL.Path)
		}
		return responsePeerCall(host, req), nil
	})
	const reasoning = `{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}`
	const call = `{"type":"function_call","id":"fc_1","name":"lookup","arguments":"{}","call_id":"call_1","status":"completed"}`
	const first = `{"id":"resp_1","output":[` + reasoning + "," + call + `],"usage":{"input_tokens":13,"output_tokens":5}}`
	const stream = "event: response.output_text.delta\ndata: " + `{"type":"response.output_text.delta","delta":"done"}` + "\n\nevent: response.completed\ndata: " + `{"type":"response.completed","response":{"id":"resp_2","usage":{"input_tokens":22,"output_tokens":4}}}` + "\n\n"
	const opts = `"model":"pool:auto:gpt-5","instructions":"answer","reasoning":{"effort":"high","summary":"auto"},"include":["reasoning.encrypted_content"],"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}],"tool_choice":"auto","parallel_tool_calls":true`
	const original = `{"role":"user","content":"weather?"}`
	const result = `{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"sun"},{"type":"input_image","image_url":"data:image/png;base64,YWJj"}]}`
	requests := []string{"{" + opts + `,"input":[` + original + "]}", "{" + opts + `,"store":false,"stream":true,"input":[` + original + "," + reasoning + "," + call + "," + result + "]}"}
	calls := 0
	host.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != openAIBase+"/responses" || bearer(req) != "test-project-key" {
			t.Fatal("not a native OpenAI request")
		}
		var got, want fields
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(requests[calls]), &want); err != nil {
			t.Fatal(err)
		}
		want["model"] = resource.Model
		want["store"] = false
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("altered request: %s", compactJSON(got))
		}
		calls++
		if calls == 1 {
			return respond(200, first), nil
		}
		resp := respond(200, stream)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	for i, body := range requests {
		w := localCall(client, "POST", "/v1/responses", body, "")
		if w.Code != 200 || w.Body.String() != []string{first, stream}[i] {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	for _, agent := range []*Agent{client, host} {
		if len(agent.metrics.rows) != 2 {
			t.Fatal("missing traces")
		}
		e := agent.metrics.rows[1].Event
		if e.Status != "success" || e.Input == nil || *e.Input != 22 || e.Output == nil || *e.Output != 4 || e.TTFT == nil {
			t.Fatal(e)
		}
	}
}

func TestSharedResponsesHostBoundaries(t *testing.T) {
	host := contributor(t)
	host.cfg.Resources = []Resource{openAIResource(t)}
	host.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("unauthorized request reached %s", req.URL.Path)
		return nil, nil
	})
	post := func(token, body string) int {
		req := httptest.NewRequest("POST", "http://contributor/peer/a/v1/responses", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp := responsePeerCall(host, req)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	const valid = `{"model":"gpt-5","input":"test"}`
	if code := post("", valid); code != 401 {
		t.Fatal(code)
	}
	if code := post("ticket", `{"model":"other","input":"test"}`); code != 404 {
		t.Fatal(code)
	}
	for _, part := range []string{
		`"store":true`, `"previous_response_id":"resp_private"`, `"conversation":"conv_private"`,
		`"background":true`, `"prompt":{"id":"pmpt_private"}`,
		`"tools":[{"type":"file_search","vector_store_ids":["vs_secret"]}]`,
		`"tools":[{"type":"namespace","tools":[{"type":"web_search"}]}]`,
		`"tools":[{"type":"function","name":"local","parameters":{"$ref":"https://example.org"}}]`,
		`"tool_choice":{"type":"mcp"}`,
		`"input":[{"type":"item_reference","id":"msg_private"}]`,
		`"input":[{"type":"message","role":"user","content":[{"type":"input_image","file_id":"file_private"}]}]`,
		`"input":[{"type":"function_call_output","output":[{"type":"input_file","file_id":"file_private"}]}]`,
	} {
		if code := post("ticket", `{"model":"gpt-5",`+part+`}`); code != 400 {
			t.Errorf("got %d for %s", code, part)
		}
	}
	host.cfg.Resources[0].Kind = "openai"
	host.cfg.Resources[0].BaseURL = "http://127.0.0.1:8080/v1"
	if code := post("ticket", valid); code != 400 {
		t.Fatal("stale inventory allowed a different host", code)
	}
}

func TestSharedResponsesOlderHost(t *testing.T) {
	client := visionClient(t, contributor(t))
	client.snap.Resources[0].Kind = "openai_api"
	calls := 0
	client.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/peer/a/v1/responses" {
			t.Fatal("downgraded to chat")
		}
		return respond(404, `{"error":{"message":"unknown route"}}`), nil
	})
	w := localCall(client, "POST", "/v1/responses", `{"model":"auto","input":"hi"}`, "")
	if calls != 1 || w.Code != 404 || !strings.Contains(w.Body.String(), "Update RelayPool") {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
}

func TestSharedResponsesFallbackIsolation(t *testing.T) {
	client := visionClient(t, contributor(t))
	client.snap.Resources[0].Kind = "openai_api"
	r := openAIResource(t)
	r.ID = "b"
	client.cfg.Resources = []Resource{r}
	client.cfg.Pools = []Pool{{Name: "ordered", Strategy: "ordered", Members: []string{"a", "b"}}}
	calls := 0
	client.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var body fields
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if req.URL.Path != "/peer/a/v1/responses" || body["store"] != false {
				t.Fatal("missing stateless relay")
			}
			return respond(503, ""), nil
		}
		if req.URL.String() != openAIBase+"/responses" || body["store"] != nil || body["model"] != r.Model {
			t.Fatal("modified local fallback", body)
		}
		return respond(200, `{"id":"resp_2"}`), nil
	})
	w := localCall(client, "POST", "/v1/responses", `{"model":"ordered","input":"hi"}`, "")
	if calls != 2 || w.Code != 200 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
}
