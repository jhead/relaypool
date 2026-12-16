package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var catalogID = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9][A-Za-z0-9._-]*$`)

const address = "127.0.0.1:11458"

const openAIBase = "https://api.openai.com/v1"

// "openai" is the existing generic Chat Completions resource type.
func hostedProvider(kind string) bool {
	return kind == "openrouter" || kind == "openai_api"
}

func capacity(configured int, kind string) int {
	if configured > 0 && configured <= 1024 {
		return configured
	}
	if hostedProvider(kind) {
		return 4
	}
	return 1
}

type Resource struct {
	Models        []string `json:"models"`
	MaxConcurrent int      `json:"max_concurrent"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	BaseURL       string   `json:"base_url"`
	Model         string   `json:"model"`
	KeyEnv        string   `json:"api_key_env"`
	RPM           int      `json:"rpm"`
	MonthlyUSD    float64  `json:"monthly_usd"`
}

// Missing models is the old single-model wire format. An explicit empty
// availability list on a peer means that it cannot currently serve a model.
func selected(models []string, legacy string) []string {
	if models != nil {
		return models
	}
	if legacy != "" {
		return []string{legacy}
	}
	return []string{}
}
func validModelID(id string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 256 && strings.IndexFunc(id, unicode.IsControl) < 0
}
func (c Config) normalized() Config {
	c.Resources = slices.Clone(c.Resources)
	for i, r := range c.Resources {
		if r.Kind == "openai" {
			if base, err := modelBase(r.BaseURL); err == nil {
				c.Resources[i].BaseURL = base
			}
		}
		c.Resources[i].Models = selected(r.Models, r.Model)
		if r.Model == "" && len(c.Resources[i].Models) > 0 {
			c.Resources[i].Model = c.Resources[i].Models[0]
		}
	}
	return c
}

// A second model or display name for an inference server still occupies the
// same backend. Hosted resources using the same key also share slots.
func (r Resource) slotKey() string {
	if hostedProvider(r.Kind) {
		if key := os.Getenv(r.KeyEnv); key != "" {
			return r.keyScope(key)
		}
		return "key-env:" + r.KeyEnv
	}
	return "backend:" + endpointKey(r.BaseURL)
}
func backendLimits(resources []Resource) map[string]int {
	limits := map[string]int{}
	for _, r := range resources {
		k := r.slotKey()
		n := capacity(r.MaxConcurrent, r.Kind)
		if limits[k] == 0 || n < limits[k] {
			limits[k] = n
		}
	}
	return limits
}

type Pool struct {
	Strategy string   `json:"strategy,omitempty"`
	Name     string   `json:"name"`
	Members  []string `json:"members"`
}
type Config struct {
	SharingPaused   bool       `json:"sharing_paused"`
	PausedResources []string   `json:"paused_resources,omitempty"`
	PrivateOnly     bool       `json:"private_only"`
	ShareAnalytics  bool       `json:"share_analytics"`
	ControlURL      string     `json:"control_url"`
	DeviceName      string     `json:"device_name"`
	Contribute      bool       `json:"contribute"`
	PeerListen      string     `json:"peer_listen"`
	AdvertiseURL    string     `json:"advertise_url"`
	Resources       []Resource `json:"resources"`
	Pools           []Pool     `json:"pools"`
}
type Team struct {
	MembershipVersion int64  `json:"membership_version,omitempty"`
	ID                string `json:"id"`
	Name              string `json:"name"`
}
type Stats struct {
	Devices   int `json:"devices"`
	Resources int `json:"resources"`
}
type Peer struct {
	Paused           bool     `json:"paused"`
	PrivatePeer      bool     `json:"private_peer,omitempty"`
	PrivateEligible  bool     `json:"private_eligible"`
	TicketExpiresAt  int64    `json:"ticket_expires_at,omitempty"`
	ConfiguredModels []string `json:"configured_models,omitempty"`
	Models           []string `json:"models"`
	MaxConcurrent    int      `json:"max_concurrent"`
	InFlight         int      `json:"in_flight"`
	Detail           string   `json:"detail,omitempty"`
	KeyUsedUSD       *float64 `json:"key_used_usd,omitempty"`
	KeyLimitUSD      *float64 `json:"key_limit_usd,omitempty"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Kind             string   `json:"kind"`
	Model            string   `json:"model"`
	BaseURL          string   `json:"base_url,omitempty"`
	Token            string   `json:"token,omitempty"`
	Online           bool     `json:"online"`
	DeviceName       string   `json:"device_name"`
	Local            bool     `json:"local"`
}
type Snapshot struct {
	DeviceID  string `json:"device_id"`
	GrantMode string `json:"grant_mode"`
	Team      Team   `json:"team"`
	Resources []Peer `json:"resources"`
	Stats     Stats  `json:"stats"`
}
type Identity struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
var envPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func homeDir() (string, error) {
	if p := os.Getenv("RELAYPOOL_HOME"); p != "" {
		return filepath.Abs(p)
	}
	h, e := os.UserHomeDir()
	return filepath.Join(h, ".relaypool"), e
}
func defaults() Config {
	h, _ := os.Hostname()
	if h == "" {
		h = "My device"
	}
	return Config{DeviceName: h, PeerListen: "127.0.0.1:11459", Resources: []Resource{}, Pools: []Pool{}}
}
func readData(dir, name string, dst any) error {
	b, e := os.ReadFile(filepath.Join(dir, name))
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func writeFile(dir, name string, b []byte) error {
	f, e := os.CreateTemp(dir, ".pending-")
	if e != nil {
		return e
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(tmp, filepath.Join(dir, name)); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func saveData(dir, name string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return writeFile(dir, name, append(b, '\n'))
}
func loopback(host string) bool {
	ip, e := netip.ParseAddr(strings.Trim(host, "[]"))
	return strings.EqualFold(host, "localhost") || e == nil && ip.Unmap().IsLoopback()
}
func tailscale(host string) bool {
	ip, e := netip.ParseAddr(host)
	return strings.HasSuffix(strings.ToLower(host), ".ts.net") || e == nil && (netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip))
}
func cleanURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("enter an HTTP(S) URL without embedded credentials, query, or fragment")
	}
	return u, nil
}
func permittedURL(raw string, ts bool) error {
	u, e := cleanURL(raw)
	if e != nil {
		return e
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) && !(ts && tailscale(u.Hostname())) {
		return errors.New("use HTTPS, loopback, or a Tailscale address")
	}
	return nil
}
func (c Config) validate() error {
	if strings.TrimSpace(c.DeviceName) == "" || len(c.DeviceName) > 128 {
		return errors.New("device_name must be 1–128 characters")
	}
	if c.ControlURL != "" {
		if e := permittedURL(c.ControlURL, false); e != nil {
			return fmt.Errorf("control_url: %w", e)
		}
	}
	if c.Contribute {
		if c.AdvertiseURL == "" || c.ControlURL == "" {
			return errors.New("contribution requires control_url and advertise_url")
		}
		if e := permittedURL(c.AdvertiseURL, true); e != nil {
			return fmt.Errorf("advertise_url: %w", e)
		}
		advertised, _ := cleanURL(c.AdvertiseURL)
		if strings.Trim(advertised.Path, "/") != "" {
			return errors.New("advertise_url must be an origin without a path")
		}
		control, _ := cleanURL(c.ControlURL)
		if loopback(advertised.Hostname()) && !loopback(control.Hostname()) {
			return errors.New("loopback advertisement requires a development control plane on loopback")
		}
		if _, _, e := net.SplitHostPort(c.PeerListen); e != nil {
			return fmt.Errorf("peer_listen: %w", e)
		}
	}
	if err := c.validatePauses(); err != nil {
		return err
	}
	if len(c.Resources) > 64 || len(c.Pools) > 128 {
		return errors.New("too many resources or pools")
	}
	seen := map[string]bool{}
	for _, r := range c.Resources {
		if !idPattern.MatchString(r.ID) || seen[r.ID] {
			return fmt.Errorf("invalid or duplicate resource ID %q", r.ID)
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.Name) == "" || len(r.Name) > 256 || strings.TrimSpace(r.Model) == "" || len(r.Model) > 256 {
			return errors.New("resource name and upstream model are required (max 256 characters)")
		}
		models := selected(r.Models, r.Model)
		if len(models) == 0 || len(models) > 256 || models[0] != r.Model {
			return errors.New("select 1–256 model IDs and use the first as the default model")
		}
		ids := map[string]bool{}
		for _, id := range models {
			if !validModelID(id) || ids[id] {
				return errors.New("model IDs must be unique, nonempty and at most 256 bytes")
			}
			ids[id] = true
			if r.Kind == "openrouter" && !catalogID.MatchString(id) {
				return errors.New("use fixed OpenRouter author/model IDs")
			}
		}
		if e := permittedURL(r.BaseURL, true); e != nil {
			return fmt.Errorf("resource %s: %w", r.Name, e)
		}
		if r.Kind == "llama" && !strings.HasSuffix(r.BaseURL, "/v1") {
			return errors.New("backend base_url must end in /v1")
		}
		if r.KeyEnv != "" && !envPattern.MatchString(r.KeyEnv) {
			return errors.New("invalid API key environment variable name")
		}
		if r.MaxConcurrent < 0 || r.MaxConcurrent > 1024 {
			return errors.New("max_concurrent must be 1–1024, or 0 for the default")
		}
		if r.RPM < 0 || r.RPM > 10000 || r.MonthlyUSD < 0 || r.MonthlyUSD > 1000000 {
			return errors.New("invalid limits")
		}
		switch r.Kind {
		case "llama", "openai":
			if _, err := modelBase(r.BaseURL); err != nil {
				return err
			}
			if isOpenRouter(r.BaseURL) {
				return errors.New("use openrouter kind for OpenRouter")
			}
			if r.MonthlyUSD != 0 {
				return errors.New("monthly_usd is supported only for OpenRouter")
			}
		case "openai_api":
			if r.BaseURL != openAIBase || r.KeyEnv == "" {
				return errors.New("OpenAI requires https://api.openai.com/v1 and a key environment variable")
			}
			if r.MonthlyUSD != 0 {
				return errors.New("monthly_usd is supported only for OpenRouter")
			}
		case "openrouter":
			if r.BaseURL != "https://openrouter.ai/api/v1" || r.KeyEnv == "" || r.RPM < 1 || r.MonthlyUSD <= 0 {
				return errors.New("OpenRouter requires its official endpoint, a key environment variable, positive RPM and a maximum key limit in USD")
			}
		default:
			return errors.New("kind must be openai, openai_api, llama or openrouter")
		}
	}
	names := map[string]bool{"auto": true}
	for _, p := range c.Pools {
		if !idPattern.MatchString(p.Name) || names[p.Name] {
			return errors.New("invalid or duplicate pool name (auto is reserved)")
		}
		names[p.Name] = true
		if p.Strategy != "" && p.Strategy != "ordered" && p.Strategy != "least_busy" {
			return errors.New("unknown pool strategy")
		}
		members := map[string]bool{}
		for _, id := range p.Members {
			if !idPattern.MatchString(id) || members[id] {
				return errors.New("invalid or duplicate pool member ID")
			}
			members[id] = true
		}
	}
	return nil
}
