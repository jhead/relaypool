package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Work struct {
	ID       string    `json:"id"`
	Pool     string    `json:"pool"`
	Resource string    `json:"resource"`
	Started  time.Time `json:"started_at"`
	Status   string    `json:"status"`
}
type Agent struct {
	privateClient, privateJSONClient *http.Client
	availableModels                  map[string][]string
	metrics                          *metricsStore
	occupancy                        map[string]int
	capacityDirty                    bool
	healthDetail                     map[string]string
	accessSlots                      chan struct{}
	spend                            spendLedger
	credits                          map[string]keyCredit
	dir, listen, admin               string
	lock                             *os.File
	ctx                              context.Context
	cancel                           context.CancelFunc
	mu                               sync.RWMutex
	edit                             sync.Mutex
	syncMu                           sync.Mutex
	cfg                              Config
	ident                            Identity
	paused, enrolling                bool
	snap                             Snapshot
	seen                             time.Time
	health                           map[string]bool
	cloudErr                         string
	active                           map[string]Work
	history                          []Work
	hits                             map[string][]int64
	peerServer                       *http.Server
	wake                             chan struct{}
	client                           *http.Client
	jsonClient                       *http.Client
}

func openAgent(dir string) (*Agent, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, e := os.OpenFile(filepath.Join(dir, "agent.lock"), os.O_RDWR|os.O_CREATE, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("another relaypool process is using this state directory")
	}
	ctx, cancel := context.WithCancel(context.Background())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = 120 * time.Second
	transport.MaxIdleConnsPerHost = 12
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	a := &Agent{occupancy: map[string]int{}, accessSlots: make(chan struct{}, 16), healthDetail: map[string]string{}, spend: newSpendLedger(), credits: map[string]keyCredit{}, dir: dir, listen: address, lock: f, ctx: ctx, cancel: cancel, cfg: defaults(), wake: make(chan struct{}, 1), health: map[string]bool{}, active: map[string]Work{}, history: []Work{}, hits: map[string][]int64{}, client: &http.Client{Transport: transport, CheckRedirect: noRedirect}, jsonClient: &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: noRedirect}}
	secure := privateTransport(transport)
	a.privateClient = &http.Client{Transport: secure, CheckRedirect: noRedirect}
	a.privateJSONClient = &http.Client{Transport: secure, Timeout: 7 * time.Second, CheckRedirect: noRedirect}
	success := false
	defer func() {
		if !success {
			a.Close()
		}
	}()
	if v := os.Getenv("RELAYPOOL_LISTEN"); v != "" {
		host, _, e := net.SplitHostPort(v)
		if e != nil || !loopback(host) {
			return nil, errors.New("RELAYPOOL_LISTEN must be a loopback host:port")
		}
		a.listen = v
	}
	if e = readData(dir, "config.json", &a.cfg); os.IsNotExist(e) {
		e = saveData(dir, "config.json", a.cfg)
	}
	if e != nil {
		return nil, e
	}
	a.cfg = a.cfg.normalized()
	if e = a.cfg.validate(); e != nil {
		return nil, e
	}
	for name, ptr := range map[string]any{"identity.json": &a.ident, "paused.json": &a.paused, "rate.json": &a.hits, "spend.json": &a.spend} {
		if e = readData(dir, name, ptr); e != nil && !os.IsNotExist(e) {
			return nil, fmt.Errorf("%s: %w", name, e)
		}
	}
	// Interrupted requests from a prior process may still be running upstream.
	for id, h := range a.spend.Holds {
		if h.Recheck.IsZero() {
			h.Recheck = time.Now().UTC().Add(5 * time.Minute)
			a.spend.Holds[id] = h
		}
	}
	if a.hits == nil {
		return nil, errors.New("invalid rate.json")
	}
	b, e := os.ReadFile(filepath.Join(dir, "admin.token"))
	if os.IsNotExist(e) {
		b = []byte(randomID(32) + "\n")
		e = writeFile(dir, "admin.token", b)
	}
	if e != nil {
		return nil, e
	}
	a.admin = strings.TrimSpace(string(b))
	if len(a.admin) < 32 {
		return nil, errors.New("invalid admin token")
	}
	a.metrics, e = openMetrics(dir)
	if e != nil {
		return nil, e
	}
	success = true
	return a, nil
}
func (a *Agent) Close() {
	a.cancel()
	a.edit.Lock()
	if a.peerServer != nil {
		a.peerServer.Close()
	}
	a.edit.Unlock()
	if a.lock != nil {
		a.lock.Close()
	}
}
func (a *Agent) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *Agent) credentials() (string, string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.ident.URL != a.cfg.ControlURL {
		return a.cfg.ControlURL, ""
	}
	return a.cfg.ControlURL, a.ident.Token
}
func (a *Agent) modelsLocked(r Resource) []string {
	if ids, probed := a.availableModels[r.ID]; probed {
		return ids
	}
	if online, probed := a.health[r.ID]; probed && !online {
		return []string{}
	}
	return selected(r.Models, r.Model)
}
func (a *Agent) peersLocked() []Peer {
	peers := make([]Peer, 0, len(a.cfg.Resources)+len(a.snap.Resources))
	own := map[string]bool{}
	limits := backendLimits(a.cfg.Resources)
	for _, r := range a.cfg.Resources {
		own[r.ID] = true
		models := a.modelsLocked(r)
		primary := r.Model
		if len(models) > 0 {
			primary = models[0]
		}
		p := Peer{PrivateEligible: r.privateEligible(), ConfiguredModels: selected(r.Models, r.Model), Models: models, MaxConcurrent: limits[r.slotKey()], InFlight: a.occupancy[r.slotKey()], Detail: a.healthDetail[r.ID], ID: r.ID, Name: r.Name, Model: primary, Kind: r.Kind, Online: a.health[r.ID], DeviceName: a.cfg.DeviceName, Local: true}
		if r.Kind == "openrouter" {
			now := time.Now()
			_, byResource := a.spend.totals("resource-"+r.ID, now)
			_, byKey := a.spend.totals(r.slotKey(), now)
			p.ReservedUSD = float64(max(byKey, byResource)) / 1e6
			if credit, ok := a.credits[r.slotKey()]; ok {
				used := float64(credit.used) / 1e6
				p.KeyUsedUSD = &used
			}
		}
		peers = append(peers, p)
	}
	for _, r := range a.snap.Resources {
		if own[r.ID] {
			continue
		}
		r.Models = selected(r.Models, r.Model)
		if r.ConfiguredModels == nil {
			r.ConfiguredModels = r.Models
		}
		r.Local = false
		r.PrivateEligible = r.privateRelayEligible()
		r.MaxConcurrent = capacity(r.MaxConcurrent, r.Kind)
		r.InFlight = max(r.InFlight, a.occupancy["peer:"+r.ID])
		r.Online = r.Online && a.peerGrantFreshLocked(r)
		if !safePeer(a.cfg.ControlURL, r) {
			r.Online = false
		}
		if !r.Online {
			r.Models = []string{}
			r.Token = ""
			r.InFlight = 0
		}
		peers = append(peers, r)
	}
	for i := range peers {
		p := &peers[i]
		p.Paused = a.cfg.resourcePaused(p.ID)
		if p.Paused {
			p.Online = false
			p.Models = []string{}
		}
	}
	return peers
}
func safePeer(control string, p Peer) bool {
	u, e := cleanURL(p.BaseURL)
	if e != nil || permittedURL(p.BaseURL, true) != nil || !idPattern.MatchString(p.ID) || u.Path != "/peer/"+p.ID+"/v1" || p.Token == "" {
		return false
	}
	if loopback(u.Hostname()) {
		cu, e := cleanURL(control)
		return e == nil && loopback(cu.Hostname())
	}
	return true
}
func (a *Agent) status() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()
	peers := a.peersLocked()
	for i := range peers {
		if !peers[i].Online {
			peers[i].Models = []string{}
		}
		peers[i].BaseURL = ""
		peers[i].Token = ""
		if a.cfg.PrivateOnly && !peers[i].PrivateEligible {
			peers[i].Detail = "Excluded by private-only routing"
		}
	}
	work := make([]Work, 0, len(a.active)+len(a.history))
	for _, w := range a.active {
		work = append(work, w)
	}
	work = append(work, a.history...)
	sort.Slice(work, func(i, j int) bool { return work[i].Started.After(work[j].Started) })
	var hits int
	cut := time.Now().Add(-time.Minute).UnixMilli()
	for _, ts := range a.hits {
		for _, t := range ts {
			if t > cut {
				hits++
			}
		}
	}
	return map[string]any{"private_only": a.cfg.PrivateOnly, "paused": a.paused, "sharing_paused": a.cfg.SharingPaused, "team": a.snap.Team, "enrolled": a.ident.Token != "" && a.ident.URL == a.cfg.ControlURL, "endpoint": "http://" + a.listen + "/v1", "resources": peers, "stats": a.snap.Stats, "workloads": work, "cloud_error": a.cloudErr, "usage": map[string]int{"requests_last_minute": hits}}
}
func openPeer(c Config) (*http.Server, net.Listener, error) {
	if !c.Contribute {
		return nil, nil, nil
	}
	l, e := net.Listen("tcp", c.PeerListen)
	if e != nil {
		return nil, nil, fmt.Errorf("peer listener: %w", e)
	}
	return &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}, l, nil
}
func (a *Agent) setPrivateMode(enabled bool) error {
	a.edit.Lock()
	defer a.edit.Unlock()
	a.mu.RLock()
	next := a.cfg
	a.mu.RUnlock()
	if next.PrivateOnly == enabled {
		return nil
	}
	next.PrivateOnly = enabled
	return a.applyConfig(next)
}
func (a *Agent) setConfig(c Config) error {
	a.edit.Lock()
	defer a.edit.Unlock()
	return a.applyConfig(c)
}

// Caller holds edit to serialize file and listener updates.
func (a *Agent) applyConfig(c Config) error {
	c = c.normalized()
	if e := c.validate(); e != nil {
		return e
	}
	a.mu.RLock()
	old := a.cfg
	busy := a.enrolling
	a.mu.RUnlock()
	if busy && old.ControlURL != c.ControlURL {
		return errors.New("enrollment in progress")
	}
	change := c.Contribute != old.Contribute || c.Contribute && (a.peerServer == nil || old.PeerListen != c.PeerListen)
	var srv *http.Server
	var ln net.Listener
	var e error
	if change {
		srv, ln, e = openPeer(c)
		if e != nil {
			return e
		}
	}
	if e = saveData(a.dir, "config.json", c); e != nil {
		if ln != nil {
			ln.Close()
		}
		return e
	}
	a.mu.Lock()
	a.cfg = c
	if old.ControlURL != c.ControlURL {
		a.snap = Snapshot{}
		a.cloudErr = ""
		a.seen = time.Time{}
	}
	a.availableModels = nil
	a.health = map[string]bool{}
	a.healthDetail = map[string]string{}
	a.mu.Unlock()
	if change {
		if a.peerServer != nil {
			a.peerServer.Close()
		}
		a.peerServer = srv
		if srv != nil {
			srv.Handler = http.HandlerFunc(a.peerHTTP)
			go srv.Serve(ln)
		}
	}
	a.signal()
	return nil
}
func (a *Agent) run() error {
	l, e := net.Listen("tcp", a.listen)
	if e != nil {
		return e
	}
	defer l.Close()
	if a.cfg.Contribute {
		if e = a.setConfig(a.cfg); e != nil {
			return e
		}
	}
	syncDone := make(chan struct{})
	go func() { defer close(syncDone); a.syncLoop() }()
	go a.metricsSyncLoop()
	s := &http.Server{Handler: http.HandlerFunc(a.localHTTP), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16384}
	go func() { <-a.ctx.Done(); s.Close() }()
	fmt.Fprintf(os.Stderr, "RelayPool listening on http://%s/v1\n", a.listen)
	e = s.Serve(l)
	a.cancel()
	<-syncDone // Order the shutdown withdrawal after the last periodic advertisement.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.sendHeartbeat(ctx, false); err != nil {
		fmt.Fprintf(os.Stderr, "Could not withdraw live resources on shutdown: %v\n", err)
	}
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
