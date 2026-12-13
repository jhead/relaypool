package main

import (
	"errors"
	"slices"
	"strings"
)

type pauseChange struct {
	Scope    string `json:"scope"`
	Resource string `json:"resource_id"`
	Paused   *bool  `json:"paused"`
}

func (c Config) resourcePaused(id string) bool {
	return slices.Contains(c.PausedResources, id)
}
func (c Config) validatePauses() error {
	if len(c.PausedResources) > 4096 {
		return errors.New("too many paused resources")
	}
	seen := map[string]bool{}
	for _, id := range c.PausedResources {
		if !idPattern.MatchString(id) || seen[id] {
			return errors.New("paused_resources requires unique resource IDs")
		}
		seen[id] = true
	}
	return nil
}

// Check both before ticket verification and when reserving a slot. A previously
// issued ticket must never override the host's current sharing preferences.
func (a *Agent) acceptsPeerLocked(id string) bool {
	return a.cfg.Contribute && !a.paused && !a.cfg.SharingPaused && !a.cfg.resourcePaused(id)
}

// An exact ID takes priority over case-insensitive display names.
func (a *Agent) lookupResourceLocked(query string) (Peer, int) {
	var match Peer
	matches := 0
	for _, p := range a.peersLocked() {
		if p.ID == query {
			return p, 1
		}
		if strings.EqualFold(p.Name, query) {
			match = p
			matches++
		}
	}
	return match, matches
}

func (a *Agent) setPause(change pauseChange) error {
	if change.Paused == nil {
		return errors.New("paused required")
	}
	if change.Scope != "resource" && change.Resource != "" {
		return errors.New("resource_id requires resource scope")
	}
	paused := *change.Paused
	a.edit.Lock()
	defer a.edit.Unlock()
	a.mu.RLock()
	c := a.cfg
	var target Peer
	var matches int
	if change.Scope == "resource" {
		target, matches = a.lookupResourceLocked(change.Resource)
	}
	a.mu.RUnlock()
	switch change.Scope {
	case "", "all":
		// Keep the original global pause file for backwards compatibility.
		if err := saveData(a.dir, "paused.json", paused); err != nil {
			return err
		}
		a.mu.Lock()
		a.paused = paused
		a.mu.Unlock()
		a.signal()
		return nil
	case "sharing":
		c.SharingPaused = paused
	case "resource":
		if strings.TrimSpace(change.Resource) == "" {
			return errors.New("resource ID or display name required")
		}
		if matches > 1 {
			return errors.New("multiple resources have that name; use an ID from relaypool status")
		}
		if matches == 0 {
			if paused || !c.resourcePaused(change.Resource) {
				return errors.New("resource not found on this device or team")
			}
			// Allow removing a stale exclusion after a peer disappears.
			target.ID = change.Resource
		}
		if c.resourcePaused(target.ID) == paused {
			return nil
		}
		c.PausedResources = slices.Clone(c.PausedResources)
		if paused {
			c.PausedResources = append(c.PausedResources, target.ID)
		} else {
			c.PausedResources = slices.DeleteFunc(c.PausedResources, func(id string) bool { return id == target.ID })
		}
	default:
		return errors.New("scope must be all, sharing or resource")
	}
	if err := c.validatePauses(); err != nil {
		return err
	}
	// Only routing preferences changed. Preserve health, active streams and the
	// peer listener, and publish the new state on the next heartbeat.
	if err := saveData(a.dir, "config.json", c); err != nil {
		return err
	}
	a.mu.Lock()
	a.cfg = c
	a.mu.Unlock()
	a.signal()
	return nil
}
