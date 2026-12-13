package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type localEndpoint struct {
	modelCatalog
	Engine     string `json:"engine"`
	Name       string `json:"name"`
	Configured bool   `json:"configured"`
	Detected   bool   `json:"detected"`
}

// Names identify presets, not a verified product or version.
func localPresets() []localEndpoint {
	return []localEndpoint{
		{Engine: "ollama", Name: "Ollama", modelCatalog: modelCatalog{"http://127.0.0.1:11434/v1", []string{}}},
		{Engine: "lmstudio", Name: "LM Studio", modelCatalog: modelCatalog{"http://127.0.0.1:1234/v1", []string{}}},
		{Engine: "llama.cpp", Name: "llama.cpp", modelCatalog: modelCatalog{"http://127.0.0.1:8080/v1", []string{}}},
	}
}

func isOpenRouter(base string) bool {
	u, err := cleanURL(base)
	return err == nil && strings.EqualFold(strings.TrimRight(u.Hostname(), "."), "openrouter.ai")
}

func endpointKey(base string) string {
	u, err := cleanURL(base)
	if err != nil {
		return base
	}
	u.Host = strings.ToLower(u.Host)
	if u.Hostname() == "localhost" {
		u.Host = "127.0.0.1" + strings.TrimPrefix(u.Host, "localhost")
	}
	return u.String()
}

func discoverLocal(ctx context.Context, client *http.Client, c Config) []localEndpoint {
	items := localPresets()
	index := map[string]int{}
	for i, p := range items {
		index[endpointKey(p.BaseURL)] = i
	}
	for _, r := range c.Resources {
		u, err := cleanURL(r.BaseURL)
		if err != nil || !loopback(u.Hostname()) {
			continue
		}
		k := endpointKey(r.BaseURL)
		if i, ok := index[k]; ok {
			items[i].Configured = true
			continue
		}
		index[k] = len(items)
		items = append(items, localEndpoint{modelCatalog: modelCatalog{r.BaseURL, []string{}}, Name: r.Name, Configured: true})
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Only query loopback presets and known local URLs. Never send a saved key.
	listen := os.Getenv("RELAYPOOL_LISTEN")
	if listen == "" {
		listen = address
	}
	self, _ := cleanURL("http://" + listen)
	var wg sync.WaitGroup
	for i := range items {
		p := &items[i]
		u, _ := cleanURL(p.BaseURL)
		if self != nil && u.Port() == self.Port() {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ids, err := listBackendModels(ctx, client, p.BaseURL, ""); err == nil {
				p.Models = ids
				p.Detected = true
			}
		}()
	}
	wg.Wait()
	return items
}

func discoverLocalCommand(dir string, args []string) error {
	all := len(args) == 1 && args[0] == "--all"
	if len(args) > 0 && !all {
		return errors.New("usage: relaypool discover [--all]")
	}
	var c Config
	if err := readData(dir, "config.json", &c); err != nil && !os.IsNotExist(err) {
		return err
	}
	client := &http.Client{Transport: privateTransport(http.DefaultTransport.(*http.Transport)), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	results := []localEndpoint{}
	for _, p := range discoverLocal(context.Background(), client, c.normalized()) {
		if p.Detected || all {
			results = append(results, p)
		}
	}
	return json.NewEncoder(os.Stdout).Encode(results)
}

func detectOne(items []localEndpoint) (*localEndpoint, error) {
	candidates := []localEndpoint{}
	for _, p := range items {
		if p.Detected && len(p.Models) > 0 {
			candidates = append(candidates, p)
		}
	}
	switch len(candidates) {
	case 0:
		return nil, errors.New("no local server advertised models; start a server or specify --url")
	case 1:
		return &candidates[0], nil
	default:
		return nil, fmt.Errorf("found %d local servers; run relaypool discover and choose --url or --engine", len(candidates))
	}
}
