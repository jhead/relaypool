package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const localGrantMode = "local-v1"
const maxGrantAge = 5 * time.Minute

func (a *Agent) peerGrantFreshLocked(p Peer) bool {
	age := time.Since(a.seen)
	if a.snap.GrantMode != localGrantMode {
		return age < 70*time.Second
	}
	return age >= 0 && age < maxGrantAge && time.Now().Unix() < p.TicketExpiresAt
}

type grantClaims struct {
	Issuer        string `json:"iss"`
	Subject       string `json:"sub"`
	Audience      string `json:"aud"`
	Team          string `json:"team"`
	Resource      string `json:"rid"`
	OwnerVersion  int64  `json:"owner_version"`
	ViewerVersion int64  `json:"viewer_version"`
	Issued        int64  `json:"iat"`
	Expires       int64  `json:"exp"`
}

// The Worker signs this one ticket format with the enrolled host's credential hash.
// No header parameter selects a verification algorithm, key, or network location.
func validGrant(raw, resource string, identity Identity, directory Snapshot, now int64) bool {
	if len(raw) > 2048 || identity.Token == "" || directory.DeviceID == "" || directory.Team.ID == "" || directory.Team.MembershipVersion < 1 {
		return false
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return false
	}
	decode := base64.RawURLEncoding.DecodeString
	signature, err := decode(parts[2])
	if err != nil {
		return false
	}
	key := sha256.Sum256([]byte(identity.Token))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return false
	}
	var header struct {
		Algorithm string `json:"alg"`
		Type      string `json:"typ"`
	}
	h, err := decode(parts[0])
	if err != nil {
		return false
	}
	decoder := json.NewDecoder(strings.NewReader(string(h)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&header) != nil || header.Algorithm != "HS256" || header.Type != "relaypool-access+jwt" {
		return false
	}
	data, err := decode(parts[1])
	var c grantClaims
	if err != nil || json.Unmarshal(data, &c) != nil {
		return false
	}
	return c.Issuer == strings.TrimRight(identity.URL, "/") && c.Audience == directory.DeviceID &&
		c.Resource == resource && c.Team == directory.Team.ID && c.OwnerVersion == directory.Team.MembershipVersion &&
		c.ViewerVersion > 0 && idPattern.MatchString(c.Subject) && c.Issued > 0 &&
		c.Issued <= now && now < c.Expires && c.Expires-c.Issued <= int64(maxGrantAge/time.Second)
}

func (a *Agent) authorizePeer(ctx context.Context, resource, ticket string) (int, error) {
	a.mu.RLock()
	identity, directory, seen, control := a.ident, a.snap, a.seen, a.cfg.ControlURL
	a.mu.RUnlock()
	if directory.GrantMode != localGrantMode {
		// Older control planes implement online ticket validation only.
		return a.cloud(ctx, "/v1/access", map[string]string{"token": ticket, "resource_id": resource}, nil)
	}
	if identity.URL != control || time.Since(seen) >= maxGrantAge || !validGrant(ticket, resource, identity, directory, time.Now().Unix()) {
		return http.StatusForbidden, errors.New("invalid or expired relay grant")
	}
	return http.StatusOK, nil
}
