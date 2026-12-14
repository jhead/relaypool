package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A larger output limit used to change the pinned provider and break
// multimodal tool requests. Exercise both sides of a shared route.
func TestOpenRouterDelegatesProviderSelection(t *testing.T) {
	host := visionHost(t)
	client := visionClient(t, host)
	var checks, calls int
	credit := "0.000001"
	auth := host.jsonClient.Transport
	host.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/v1/key" {
			return auth.RoundTrip(req)
		}
		checks++
		return respond(200, `{"data":{"limit":5,"limit_remaining":`+credit+`,"limit_reset":"monthly"}}`), nil
	})
	for _, tc := range []struct {
		key   string
		limit int
	}{
		{"max_tokens", 16384}, {"max_tokens", 32768}, {"max_completion_tokens", 32768}, {"max_tokens", 131072}, {"", 0},
	} {
		host.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.String() != "https://openrouter.ai/api/v1/chat/completions" || bearer(req) != "provider-key" {
				t.Fatal("unexpected dispatch")
			}
			var b fields
			if err := json.NewDecoder(req.Body).Decode(&b); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"provider", "plugins", "max_price", "allow_fallbacks", "require_parameters", "only"} {
				if _, ok := b[k]; ok {
					t.Fatalf("injected %s", k)
				}
			}
			for _, k := range []string{"max_tokens", "max_completion_tokens"} {
				if k == tc.key && b[k] != float64(tc.limit) || k != tc.key && b[k] != nil {
					t.Fatalf("changed %s for %+v", k, tc)
				}
			}
			if len(array(b["tools"])) != 1 || !strings.Contains(compactJSON(b["messages"]), "data:image/png;base64,YWJj") || b["model"] != visionModel {
				t.Fatal("changed image, model or tools")
			}
			return respond(200, `{"choices":[],"usage":{"cost":0.000001}}`), nil
		})
		b := fields{"model": "pool:auto:" + visionModel,
			"messages": []fields{{"role": "user", "content": []fields{{"type": "image_url", "image_url": fields{"url": "data:image/png;base64,YWJj"}}}}},
			"tools":    []fields{{"type": "function", "function": fields{"name": "identify"}}}}
		if tc.key != "" {
			b[tc.key] = tc.limit
		}
		w := localCall(client, "POST", "/v1/chat/completions", compactJSON(b), "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	p := host.peersLocked()[0]
	if p.KeyLimitUSD == nil || *p.KeyLimitUSD != 5 || p.KeyUsedUSD == nil || *p.KeyUsedUSD != 4.999999 {
		t.Fatal("wrong key usage or limit")
	}
	credit = "0"
	if w := localCall(client, "POST", "/v1/chat/completions", chatWith(visionModel), ""); w.Code != 429 {
		t.Fatal("exhausted key accepted", w.Code)
	}
	if calls != 5 || checks != 6 {
		t.Fatal("unexpected number of dispatches or key checks", calls, checks)
	}
	if _, err := os.Stat(filepath.Join(host.dir, "spend.json")); !os.IsNotExist(err) {
		t.Fatal("created local spend ledger")
	}
}

func TestOpenRouterIgnoresOldLedger(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "spend.json")
	const original = "old ledger data"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := openAgent(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatal("changed old ledger")
	}
}
