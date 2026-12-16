package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const usage = `RelayPool — local inference router

  relaypool serve
  relaypool enroll --control URL [--name NAME] [--serve]
       [--detect | --engine ollama|lmstudio|llama.cpp | --url URL | --openai | --openrouter]
       [--model ID ... | --all-models] [--api-key-env NAME] [--advertise URL --listen HOST:PORT]
  relaypool discover [--all]
  relaypool harness list [--model ID]
  relaypool harness show|add|remove codex|claude|opencode|hermes [--model ID]
  relaypool resource set (--detect | --engine ENGINE | --url URL | --openai | --openrouter)
       [--resource-name NAME] [--model ID ... | --all-models] [--api-key-env NAME]
       [--max-concurrent N] [--rpm N] [--monthly-usd USD]
  relaypool resource remove ID
  relaypool resource pause|resume ID_OR_NAME
  relaypool sharing pause|resume
  relaypool pool set NAME least_busy|ordered RESOURCE_ID ...
  relaypool pool remove NAME
  relaypool config apply FILE|-
  relaypool analytics [--scope local|team] [--role client|contributor] [--hours 24]
       [--pool NAME] [--model ID] [--resource ID]
  relaypool models [--url URL | --openai] [--api-key-env NAME]
  relaypool status | config | pause | resume | invite | join CODE
  relaypool check RESOURCE_ID_OR_NAME
  relaypool private-only [on|off]
  relaypool devices | revoke DEVICE_ID

RELAYPOOL_HOME overrides ~/.relaypool. RELAYPOOL_LISTEN overrides 127.0.0.1:11458.
`

func main() {
	if e := execute(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func execute(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "models" {
		return discoverCommand(args[1:])
	}
	dir, e := homeDir()
	if e != nil {
		return e
	}
	switch args[0] {
	case "harness":
		return harnessCommand(dir, args[1:])
	case "discover":
		return discoverLocalCommand(dir, args[1:])
	case "analytics":
		return analyticsCommand(dir, args[1:])
	case "sharing":
		if len(args) != 2 || (args[1] != "pause" && args[1] != "resume") {
			return errors.New("usage: relaypool sharing pause|resume")
		}
		return adminRequest(dir, "POST", "/admin/pause", map[string]any{"scope": "sharing", "paused": args[1] == "pause"}, nil)
	case "resource", "pool":
		if args[0] == "resource" && len(args) == 3 && (args[1] == "pause" || args[1] == "resume") {
			return adminRequest(dir, "POST", "/admin/pause", map[string]any{"scope": "resource", "resource_id": args[2], "paused": args[1] == "pause"}, nil)
		}
		return editRunningConfig(dir, args)
	case "config":
		if len(args) > 1 {
			return editRunningConfig(dir, args)
		}
	}
	if args[0] != "serve" && args[0] != "enroll" {
		return cliRequest(dir, args)
	}
	a, e := openAgent(dir)
	if e != nil {
		return e
	}
	defer a.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		select {
		case <-ctx.Done():
			a.cancel()
		case <-a.ctx.Done():
		}
	}()
	if args[0] == "serve" {
		if len(args) != 1 {
			return errors.New(usage)
		}
		return a.run()
	}
	f := flag.NewFlagSet("enroll", flag.ContinueOnError)
	c := a.cfg
	control := f.String("control", c.ControlURL, "Cloudflare control origin")
	name := f.String("name", c.DeviceName, "Device name")
	var endpoint endpointFlags
	endpoint.bind(f)
	advertise := f.String("advertise", c.AdvertiseURL, "Network origin for peer inference")
	listen := f.String("listen", c.PeerListen, "Peer bind address")
	privateOnly := f.Bool("private-only", c.PrivateOnly, "Limit inference to loopback and verified Tailscale routes")
	share := f.Bool("share-analytics", c.ShareAnalytics, "Share metadata and usage from this router with its team")
	serve := f.Bool("serve", false, "Run after enrollment")
	if e = f.Parse(args[1:]); e != nil {
		return e
	}
	if len(f.Args()) != 0 {
		return errors.New(usage)
	}
	c.PrivateOnly = *privateOnly
	c.ShareAnalytics = *share
	c.ControlURL = strings.TrimRight(*control, "/")
	c.DeviceName = *name
	c.PeerListen = *listen
	c.AdvertiseURL = strings.TrimRight(*advertise, "/")
	if e = endpoint.apply(ctx, f, &c, true); e != nil {
		return e
	}
	c.Contribute = c.AdvertiseURL != ""
	c = c.normalized()
	if e = c.validate(); e != nil {
		return e
	}
	if e = saveData(dir, "config.json", c); e != nil {
		return e
	}
	a.cfg = c
	// Reuse a still-enrolled device on a retry. Reenrolling it as a new
	// device would leave its existing cloud resource IDs bound to the old one.
	authenticated := false
	if _, token := a.credentials(); token != "" {
		st, err := a.cloud(ctx, "/v1/snapshot", nil, nil)
		if err == nil {
			authenticated = true
		} else if st != 401 {
			return fmt.Errorf("could not verify existing enrollment: %w", err)
		}
	}
	if !authenticated {
		result, e := a.startEnroll(ctx)
		if e != nil {
			return e
		}
		fmt.Printf("Open %s\nEnter code %s\n", result.URI, result.UserCode)
		if e = a.pollEnrollment(result.DeviceCode); e != nil {
			return e
		}
	}
	fmt.Println("Device enrolled.")
	if *serve {
		return a.run()
	}
	return nil
}
func cliRequest(dir string, args []string) error {
	routes := map[string]string{"status": "/admin/status", "config": "/admin/config", "pause": "/admin/pause", "resume": "/admin/pause", "invite": "/admin/invites", "join": "/admin/invites/join", "devices": "/admin/devices", "revoke": "/admin/devices/", "check": "/admin/reachability", "private-only": "/admin/private-only"}
	path, ok := routes[args[0]]
	if !ok {
		return errors.New(usage)
	}
	var in any
	switch args[0] {
	case "check":
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" || len(args[1]) > 256 {
			return errors.New("usage: relaypool check RESOURCE_ID_OR_NAME (see relaypool status)")
		}
		in = map[string]string{"resource_id": args[1]}
	case "private-only":
		if len(args) > 2 || (len(args) == 2 && args[1] != "on" && args[1] != "off") {
			return errors.New("usage: relaypool private-only [on|off]")
		}
		if len(args) == 2 {
			in = map[string]bool{"private_only": args[1] == "on"}
		}
	case "revoke":
		if len(args) != 2 || !idPattern.MatchString(args[1]) {
			return errors.New("usage: relaypool revoke DEVICE_ID")
		}
		path += args[1]
	case "pause", "resume":
		in = map[string]bool{"paused": args[0] == "pause"}
	case "invite":
		in = struct{}{}
	case "join":
		if len(args) != 2 {
			return errors.New("usage: relaypool join CODE")
		}
		in = map[string]string{"code": args[1]}
	}
	if args[0] != "join" && args[0] != "revoke" && args[0] != "check" && args[0] != "private-only" && len(args) != 1 {
		return errors.New(usage)
	}
	method := "GET"
	if args[0] == "revoke" {
		method = "DELETE"
	} else if in != nil {
		method = "POST"
	}
	return adminRequest(dir, method, path, in, nil)
}

func adminRequest(dir, method, path string, in, out any) error {
	token, e := os.ReadFile(filepath.Join(dir, "admin.token"))
	if e != nil {
		return e
	}
	addr := os.Getenv("RELAYPOOL_LISTEN")
	if addr == "" {
		addr = address
	}
	local := "http://" + addr
	if u, e := cleanURL(local); e != nil || !loopback(u.Hostname()) {
		return errors.New("local admin requires a loopback address")
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, local+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("cannot reach running daemon: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 200 && out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	if path == "/admin/reachability" && resp.StatusCode == 200 {
		var result reachabilityReport
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return err
		}
		if !result.Reachable {
			return errors.New("connection check failed")
		}
		return nil
	}
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
