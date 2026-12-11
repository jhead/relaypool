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

func TestDiscoverBackendCatalogAndCredentials(t *testing.T) {
	t.Setenv("RELAYPOOL_TEST_LLAMA_KEY", "example-key")
	a := testAgent(t)
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "http://127.0.0.1:8080/v1/models" || req.Method != "GET" || req.Header.Get("Authorization") != "Bearer example-key" {
			t.Fatal("unexpected upstream request")
		}
		return respond(200, `{"data":[{"id":"z"},{"id":"a/model.gguf"},{"id":"z"},{"id":"audio","architecture":{"output_modalities":["audio"]}},{"id":""}]}`), nil
	})
	body := `{"base_url":"http://127.0.0.1:8080","api_key_env":"RELAYPOOL_TEST_LLAMA_KEY"}`
	if w := localCall(a, "POST", "/admin/models", body, ""); w.Code != 401 {
		t.Fatalf("expected admin protection, got %d", w.Code)
	}
	w := localCall(a, "POST", "/admin/models", body, a.admin)
	var result modelCatalog
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !slices.Equal(result.Models, []string{"a/model.gguf", "z"}) || result.BaseURL != "http://127.0.0.1:8080/v1" {
		t.Fatalf("unexpected catalog: %s", w.Body.String())
	}
	if _, err := singleModel(result); err == nil || !strings.Contains(err.Error(), "--model") {
		t.Fatal("multiple IDs require a choice")
	}
	for _, raw := range []string{"http://127.0.0.1:8080/v1/", "http://127.0.0.1:8080/v1/models"} {
		base, err := modelBase(raw)
		if err != nil || base != result.BaseURL {
			t.Fatalf("bad normalization %s", raw)
		}
	}
	if id, err := singleModel(modelCatalog{Models: []string{"qwen"}}); id != "qwen" || err != nil {
		t.Fatal(id, err)
	}
	if _, err := singleModel(modelCatalog{}); err == nil {
		t.Fatal("selected from empty list")
	}
}

func TestDiscoveryRejectsRedirectAndInvalidResponse(t *testing.T) {
	a := testAgent(t)
	received := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received = true }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer source.Close()
	if _, err := discoverBackend(context.Background(), a.jsonClient, discoveryRequest{BaseURL: source.URL, Key: "test"}); err == nil || received {
		t.Fatal("followed model catalog redirect")
	}
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":"qwen"}`} {
		a.jsonClient.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return respond(200, body), nil })
		if _, err := discoverBackend(context.Background(), a.jsonClient, discoveryRequest{BaseURL: source.URL}); err == nil {
			t.Fatal("accepted malformed catalog")
		}
	}
}
