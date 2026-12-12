package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
)

type discoveryRequest struct {
	BaseURL string `json:"base_url"`
	KeyEnv  string `json:"api_key_env,omitempty"`
	Key     string `json:"api_key,omitempty"`
}

type modelCatalog struct {
	BaseURL string   `json:"base_url"`
	Models  []string `json:"models"`
}

func modelBase(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if err := permittedURL(raw, true); err != nil {
		return "", err
	}
	u, _ := cleanURL(raw)
	switch {
	case u.Path == "":
		u.Path = "/v1"
	case strings.HasSuffix(u.Path, "/v1/models"):
		u.Path = strings.TrimSuffix(u.Path, "/models")
	case !strings.HasSuffix(u.Path, "/v1"):
		return "", errors.New("enter the server origin or its API base ending in /v1")
	}
	return u.String(), nil
}

func listBackendModels(ctx context.Context, client *http.Client, base, key string) ([]string, error) {
	var catalog struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture struct {
				Output []string `json:"output_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	status, err := callJSON(ctx, client, "GET", base+"/models", key, nil, &catalog)
	if err != nil {
		if status == 401 || status == 403 {
			return nil, errors.New("the server denied model discovery; check the backend API key")
		}
		return nil, fmt.Errorf("could not list backend models: %w", err)
	}
	if catalog.Data == nil {
		return nil, errors.New("invalid model catalog: expected a data array")
	}
	models := make([]string, 0, len(catalog.Data))
	for _, m := range catalog.Data {
		if strings.TrimSpace(m.ID) == "" || len(m.ID) > 256 || strings.IndexFunc(m.ID, unicode.IsControl) >= 0 {
			continue
		}
		if len(m.Architecture.Output) > 0 && !slices.Contains(m.Architecture.Output, "text") {
			continue
		}
		if base == "https://openrouter.ai/api/v1" && !catalogID.MatchString(m.ID) {
			continue
		}
		models = append(models, m.ID)
	}
	slices.Sort(models)
	return slices.Compact(models), nil
}

func discoverBackend(ctx context.Context, client *http.Client, req discoveryRequest) (modelCatalog, error) {
	base, err := modelBase(req.BaseURL)
	if err != nil {
		return modelCatalog{}, err
	}
	key := req.Key
	if req.KeyEnv != "" {
		if !envPattern.MatchString(req.KeyEnv) {
			return modelCatalog{}, errors.New("invalid key environment variable name")
		}
		if key == "" {
			key = os.Getenv(req.KeyEnv)
			if key == "" {
				return modelCatalog{}, errors.New("configured key environment variable is unset")
			}
		}
	}
	models, err := listBackendModels(ctx, client, base, key)
	return modelCatalog{BaseURL: base, Models: models}, err
}

func singleModel(c modelCatalog) (string, error) {
	switch len(c.Models) {
	case 0:
		return "", errors.New("no chat models advertised by the server")
	case 1:
		return c.Models[0], nil
	default:
		return "", fmt.Errorf("server advertises multiple models; select IDs with repeated --model or use --all-models. Available: %s", strings.Join(c.Models, ", "))
	}
}

func discoverCommand(args []string) error {
	flags := flag.NewFlagSet("models", flag.ContinueOnError)
	base := flags.String("url", "http://127.0.0.1:8080/v1", "Inference server origin or /v1 base URL")
	strict := flags.Bool("private-only", false, "Require loopback or verified Tailscale discovery")
	keyEnv := flags.String("api-key-env", "", "Environment variable containing the backend API key")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: relaypool models [--url URL] [--api-key-env NAME]")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dir, err := homeDir()
	if err != nil {
		return err
	}
	var conf Config
	if err = readData(dir, "config.json", &conf); err != nil && !os.IsNotExist(err) {
		return err
	}
	transport.Proxy = nil
	if *strict || conf.PrivateOnly {
		if !privateTargetURL(*base, true) {
			return errPrivateTarget
		}
		transport = privateTransport(transport)
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	result, err := discoverBackend(context.Background(), client, discoveryRequest{BaseURL: *base, KeyEnv: *keyEnv})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

type llamaEnrollment struct {
	Base          string
	KeyEnv        string
	MaxConcurrent int
	Models        []string
	All           bool
}

func (l llamaEnrollment) configure(ctx context.Context, client *http.Client, c *Config) error {
	base, err := modelBase(l.Base)
	if err != nil {
		return err
	}
	if c.PrivateOnly && !privateTargetURL(base, true) {
		return errPrivateTarget
	}
	if l.All && len(l.Models) > 0 {
		return errors.New("use --all-models or repeated --model values")
	}
	// Match by canonical endpoint so adding a model never creates a second
	// resource or invalidates existing pool references.
	index := -1
	for i, r := range c.Resources {
		if r.Kind == "llama" && r.BaseURL == base {
			if index < 0 {
				index = i
			}
			if len(l.Models) > 0 && r.Model == l.Models[0] {
				index = i
				break
			}
		}
	}
	r := Resource{Kind: "llama", ID: randomID(16), Name: c.DeviceName, BaseURL: base}
	if index >= 0 {
		r = c.Resources[index]
	}
	if l.KeyEnv != "" {
		r.KeyEnv = l.KeyEnv
	}
	if l.MaxConcurrent > 0 {
		r.MaxConcurrent = l.MaxConcurrent
	}
	models := l.Models
	if l.All || len(models) == 0 && index < 0 {
		catalog, err := discoverBackend(ctx, client, discoveryRequest{BaseURL: base, KeyEnv: r.KeyEnv})
		if err != nil {
			return err
		}
		if l.All {
			models = catalog.Models
		} else {
			id, err := singleModel(catalog)
			if err != nil {
				return err
			}
			models = []string{id}
		}
	} else if len(models) == 0 {
		models = selected(r.Models, r.Model)
	}
	if len(models) == 0 || len(models) > 256 {
		return errors.New("select between 1 and 256 advertised model IDs")
	}
	seen := map[string]bool{}
	r.Models = make([]string, 0, len(models))
	for _, id := range models {
		if !validModelID(id) {
			return errors.New("invalid model ID")
		}
		if !seen[id] {
			seen[id] = true
			r.Models = append(r.Models, id)
		}
	}
	r.Model = r.Models[0]
	if index < 0 {
		c.Resources = append(c.Resources, r)
	} else {
		c.Resources[index] = r
	}
	return nil
}
