package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

type endpointFlags struct {
	endpointEnrollment
	engine  string
	detect  bool
	rpm     int
	monthly float64
}

func (f *endpointFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.Base, "url", "", "OpenAI-compatible API base URL")
	fs.StringVar(&f.Base, "llama-url", "", "Alias for --url")
	fs.StringVar(&f.engine, "engine", "", "Local preset: ollama, lmstudio or llama.cpp")
	fs.BoolVar(&f.detect, "detect", false, "Use the sole local server advertising models")
	fs.BoolVar(&f.OpenAI, "openai", false, "Use the OpenAI API (default key variable OPENAI_API_KEY)")
	fs.BoolVar(&f.OpenRouter, "openrouter", false, "Use OpenRouter with a dedicated capped key")
	fs.StringVar(&f.Name, "resource-name", "", "Resource display name")
	fs.StringVar(&f.KeyEnv, "api-key-env", "", "Name of the variable holding the backend key")
	fs.IntVar(&f.MaxConcurrent, "max-concurrent", 0, "Simultaneous requests across all selected models")
	fs.IntVar(&f.rpm, "rpm", 0, "Requests per minute")
	fs.Float64Var(&f.monthly, "monthly-usd", 0, "Maximum permitted OpenRouter key limit in USD")
	fs.BoolVar(&f.All, "all-models", false, "Select all currently advertised model IDs")
	fs.Func("model", "Model ID, repeat for multiple models (default first)", func(id string) error {
		if !validModelID(id) {
			return errors.New("invalid model ID")
		}
		f.Models = append(f.Models, id)
		return nil
	})
}

func (f *endpointFlags) apply(ctx context.Context, fs *flag.FlagSet, c *Config, optional bool) error {
	sources := 0
	fs.Visit(func(v *flag.Flag) {
		switch v.Name {
		case "url", "llama-url", "engine":
			sources++
		case "rpm":
			f.RPM = &f.rpm
		case "monthly-usd":
			f.Monthly = &f.monthly
		}
	})
	if f.detect {
		sources++
	}
	if f.OpenAI {
		sources++
	}
	if f.OpenRouter {
		sources++
	}
	if optional && sources == 0 && len(f.Models) == 0 && !f.All && f.KeyEnv == "" && f.Name == "" && f.MaxConcurrent == 0 && f.RPM == nil && f.Monthly == nil {
		return nil
	}
	if sources != 1 {
		return errors.New("choose one of --url, --detect, --engine, --openai or --openrouter")
	}
	if f.MaxConcurrent < 0 || f.MaxConcurrent > 1024 {
		return errors.New("--max-concurrent must be between 1 and 1024, or 0 for default")
	}
	if f.Monthly != nil && !f.OpenRouter {
		return errors.New("--monthly-usd requires --openrouter")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if f.detect || c.PrivateOnly {
		transport = privateTransport(transport)
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	switch {
	case f.detect:
		if f.KeyEnv != "" {
			return errors.New("specify an explicit --url or --engine for credentialed discovery")
		}
		p, err := detectOne(discoverLocal(ctx, client, *c))
		if err != nil {
			return err
		}
		f.Detected = p
		f.Base = p.BaseURL
		if !p.Configured && f.Name == "" && !optional {
			f.Name = p.Name
		}
	case f.engine != "":
		for _, p := range localPresets() {
			if f.engine == p.Engine {
				f.Base = p.BaseURL
				if f.Name == "" && !optional && !slices.ContainsFunc(c.Resources, func(r Resource) bool { return endpointKey(r.BaseURL) == p.BaseURL }) {
					f.Name = p.Name
				}
				break
			}
		}
		if f.Base == "" {
			return errors.New("choose ollama, lmstudio or llama.cpp")
		}
	case f.OpenAI:
		f.Base = openAIBase
	case f.OpenRouter:
		f.Base = "https://openrouter.ai/api/v1"
	}
	return f.configure(ctx, client, c)
}

func editRunningConfig(dir string, args []string) error {
	var c Config
	if args[0] == "config" {
		if len(args) != 3 || args[1] != "apply" {
			return errors.New("usage: relaypool config apply FILE|-")
		}
		file := os.Stdin
		if args[2] != "-" {
			var err error
			file, err = os.Open(args[2])
			if err != nil {
				return err
			}
			defer file.Close()
		}
		d := json.NewDecoder(file)
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			return err
		}
		if d.Decode(new(any)) != io.EOF {
			return errors.New("expected one config object")
		}
		if c.Resources == nil || c.Pools == nil {
			return errors.New("provide the full configuration including resources and pools")
		}
	} else {
		if len(args) < 3 {
			return errors.New(usage)
		}
		if err := adminRequest(dir, "GET", "/admin/config", nil, &c); err != nil {
			return err
		}
		switch args[0] + " " + args[1] {
		case "resource set":
			fs := flag.NewFlagSet("resource set", flag.ContinueOnError)
			var flags endpointFlags
			flags.bind(fs)
			if err := fs.Parse(args[2:]); err != nil {
				return err
			}
			if fs.NArg() != 0 {
				return errors.New(usage)
			}
			if err := flags.apply(context.Background(), fs, &c, false); err != nil {
				return err
			}
		case "resource remove":
			if len(args) != 3 {
				return errors.New(usage)
			}
			id := args[2]
			i := slices.IndexFunc(c.Resources, func(r Resource) bool { return r.ID == id })
			if i < 0 {
				return errors.New("unknown local resource ID")
			}
			for _, p := range c.Pools {
				if slices.Contains(p.Members, id) {
					return fmt.Errorf("remove this resource from pool %q first", p.Name)
				}
			}
			c.Resources = slices.Delete(c.Resources, i, i+1)
			c.PausedResources = slices.DeleteFunc(c.PausedResources, func(v string) bool { return v == id })
		case "pool set":
			if len(args) < 5 {
				return errors.New(usage)
			}
			p := Pool{Name: args[2], Strategy: args[3], Members: args[4:]}
			i := slices.IndexFunc(c.Pools, func(x Pool) bool { return x.Name == p.Name })
			if i < 0 {
				c.Pools = append(c.Pools, p)
			} else {
				c.Pools[i] = p
			}
		case "pool remove":
			if len(args) != 3 {
				return errors.New(usage)
			}
			i := slices.IndexFunc(c.Pools, func(p Pool) bool { return p.Name == args[2] })
			if i < 0 {
				return errors.New("unknown pool")
			}
			c.Pools = slices.Delete(c.Pools, i, i+1)
		default:
			return errors.New(usage)
		}
	}
	c = c.normalized()
	if err := c.validate(); err != nil {
		return err
	}
	return adminRequest(dir, "PUT", "/admin/config", c, nil)
}

func analyticsCommand(dir string, args []string) error {
	fs := flag.NewFlagSet("analytics", flag.ContinueOnError)
	query := url.Values{}
	for _, name := range []string{"scope", "role", "hours", "pool", "model", "resource"} {
		fs.Func(name, "Filter by "+name, func(value string) error { query.Set(name, value); return nil })
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if _, err := readFilter(query); err != nil {
		return err
	}
	return adminRequest(dir, "GET", "/admin/analytics?"+query.Encode(), nil, nil)
}
