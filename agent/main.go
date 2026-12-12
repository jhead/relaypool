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
       [--llama-url URL [--model MODEL ... | --all-models] [--api-key-env NAME] --advertise URL --listen HOST:PORT]
  relaypool models [--url URL] [--api-key-env NAME]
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
	llama := f.String("llama-url", "", "llama.cpp base URL ending in /v1")
	var models []string
	f.Func("model", "Select a llama.cpp model ID; repeat for multiple models", func(id string) error {
		if !validModelID(id) {
			return errors.New("invalid model ID")
		}
		models = append(models, id)
		return nil
	})
	all := f.Bool("all-models", false, "Select the entire currently advertised llama.cpp catalog")
	keyEnv := f.String("api-key-env", "", "Environment variable containing the llama.cpp API key")
	advertise := f.String("advertise", c.AdvertiseURL, "Network origin for peer inference")
	listen := f.String("listen", c.PeerListen, "Peer bind address")
	privateOnly := f.Bool("private-only", c.PrivateOnly, "Limit inference to loopback and verified Tailscale routes")
	share := f.Bool("share-analytics", c.ShareAnalytics, "Share metadata and usage from this router with its team")
	slots := f.Int("max-concurrent", 0, "Maximum simultaneous requests for this llama resource (default 1)")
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
	if *slots < 0 || *slots > 1024 {
		return errors.New("--max-concurrent must be between 1 and 1024, or 0 for default")
	}
	if *slots > 0 && *llama == "" {
		return errors.New("--max-concurrent requires --llama-url")
	}
	if *llama != "" || len(models) > 0 || *all || *keyEnv != "" {
		if *llama == "" {
			return errors.New("model selection and --api-key-env require --llama-url")
		}
		opts := llamaEnrollment{Base: *llama, KeyEnv: *keyEnv, MaxConcurrent: *slots, Models: models, All: *all}
		client := a.jsonClient
		if c.PrivateOnly {
			base, err := modelBase(*llama)
			if err != nil || !privateTargetURL(base, true) {
				return errors.New("private inference requires loopback or a Tailscale backend")
			}
			client = a.privateJSONClient
		}
		if e = opts.configure(ctx, client, &c); e != nil {
			return e
		}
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
	method := "GET"
	if args[0] == "revoke" {
		method = "DELETE"
	}
	var body io.Reader
	if in != nil {
		method = "POST"
		b, _ := json.Marshal(in)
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
	if args[0] == "check" && resp.StatusCode == 200 {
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
	io.Copy(os.Stdout, io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
