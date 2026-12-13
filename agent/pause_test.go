package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func pauseRequest(t *testing.T, a *Agent, body string) {
	t.Helper()
	if w := localCall(a, "POST", "/admin/pause", body, a.admin); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}

func TestScopedPausesAndSharing(t *testing.T) {
	a := contributor(t)
	a.cfg.AdvertiseURL = "https://desktop.test"
	a.cfg.Resources[0].Name = "Desktop"
	a.cfg.Resources[0].Models = []string{"actual-a", "alias"}
	a.health = map[string]bool{"a": true, "b": true}
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) { return respond(200, r.URL.Path), nil })
	peer := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		peerCall(a, w, context.Background(), chat)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	local := func(model string, want int, path string) {
		t.Helper()
		w := localCall(a, "POST", "/v1/chat/completions", strings.Replace(chat, "custom", model, 1), "")
		if w.Code != want || !strings.Contains(w.Body.String(), path) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	verifyBeat := func(live int) {
		t.Helper()
		b := a.heartbeatLocked(true)
		if len(b.Configured) != 2 || len(b.Resources) != live || live == 1 && b.Resources[0].ID != "b" {
			t.Fatal(b)
		}
	}
	peer(200)
	pauseRequest(t, a, `{"scope":"resource","resource_id":"desktop","paused":true}`)
	pauseRequest(t, a, `{"scope":"resource","resource_id":"a","paused":true}`)
	if len(a.cfg.PausedResources) != 1 {
		t.Fatal("pause should be idempotent")
	}
	verifyBeat(1)
	peer(503)
	local("actual-a", 503, "")
	local("alias", 503, "")
	local("custom", 200, "/b/")
	local("auto", 200, "/b/")
	models := localCall(a, "GET", "/v1/models", "", "").Body.String()
	if strings.Contains(models, "actual-a") || strings.Contains(models, "alias") || !strings.Contains(models, "actual-b") {
		t.Fatal(models)
	}
	p := a.status()["resources"].([]Peer)[0]
	if !p.Paused || p.Online || len(p.Models) != 0 || len(p.ConfiguredModels) != 2 {
		t.Fatal(p)
	}
	pauseRequest(t, a, `{"scope":"sharing","paused":true}`)
	verifyBeat(0)
	pauseRequest(t, a, `{"paused":true}`)
	local("custom", 503, "")
	pauseRequest(t, a, `{"paused":false}`)
	local("custom", 200, "/b/")
	var saved Config
	if err := readData(a.dir, "config.json", &saved); err != nil || !saved.SharingPaused || !saved.resourcePaused("a") || !saved.Contribute {
		t.Fatal(err, saved)
	}
	pauseRequest(t, a, `{"scope":"resource","resource_id":"a","paused":false}`)
	local("custom", 200, "/a/")
	verifyBeat(0)
	peer(503)
	pauseRequest(t, a, `{"scope":"sharing","paused":false}`)
	verifyBeat(2)
	peer(200)
}

func TestPauseDuringRequestAllowsCompletionAndPreventsNewWork(t *testing.T) {
	a := contributor(t)
	started := make(chan struct{})
	finish := make(chan struct{})
	a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/a/") {
			close(started)
			<-finish
		}
		return respond(200, r.URL.Path), nil
	})
	complete := make(chan int, 1)
	go func() { w := httptest.NewRecorder(); peerCall(a, w, context.Background(), chat); complete <- w.Code }()
	<-started
	pauseRequest(t, a, `{"scope":"resource","resource_id":"a","paused":true}`)
	w := localCall(a, "POST", "/v1/chat/completions", chat, "")
	close(finish)
	if <-complete != 200 || w.Code != 200 || !strings.Contains(w.Body.String(), "/b/") {
		t.Fatal(w.Body.String())
	}
	// Even without a health probe, an explicitly paused resource cannot be used.
	if w := localCall(a, "POST", "/v1/chat/completions", strings.Replace(chat, "custom", "actual-a", 1), ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestPauseRejectsAmbiguousOrInvalidChanges(t *testing.T) {
	a := testAgent(t)
	setPool(a, "ordered")
	a.cfg.Resources[0].Name = "same"
	a.cfg.Resources[1].Name = "Same"
	for _, body := range []string{`{"scope":"resource","resource_id":"same","paused":true}`, `{"scope":"resource","paused":true}`, `{"scope":"wrong","paused":true}`, `{"resource_id":"a","paused":true}`, `{"scope":"resource","resource_id":"gone","paused":true}`, `{"scope":"sharing"}`} {
		if w := localCall(a, "POST", "/admin/pause", body, a.admin); w.Code != 400 {
			t.Fatal(w.Code, body)
		}
	}
	if w := localCall(a, "POST", "/admin/pause", `{"scope":"sharing","paused":true}`, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if a.paused || a.cfg.SharingPaused || len(a.cfg.PausedResources) != 0 {
		t.Fatal("unexpected change")
	}
}
