package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

func fixtureGrant(c grantClaims, token string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"relaypool-access+jwt"}`))
	payload, _ := json.Marshal(c)
	body := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	key := sha256.Sum256([]byte(token))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestLocalGrantsStayScopedWithoutCloud(t *testing.T) {
	a := testAgent(t)
	now := time.Now()
	a.ident = Identity{URL: "https://control.example", Token: "fixture-device-credential"}
	a.cfg.ControlURL = a.ident.URL
	a.snap = Snapshot{GrantMode: localGrantMode, DeviceID: "host", Team: Team{ID: "team", MembershipVersion: 2}}
	a.seen = now
	claims := grantClaims{Issuer: a.ident.URL, Subject: "client", Audience: a.snap.DeviceID, Team: a.snap.Team.ID, Resource: "gpu", OwnerVersion: 2, ViewerVersion: 1, Issued: now.Unix(), Expires: now.Add(maxGrantAge).Unix()}
	raw := fixtureGrant(claims, a.ident.Token)
	cloudCalls := 0
	a.jsonClient.Transport = transportFunc(func(*http.Request) (*http.Response, error) { cloudCalls++; return nil, errors.New("offline") })
	if err := a.refreshSnapshot(context.Background()); err == nil {
		t.Fatal("expected offline refresh")
	}
	if st, err := a.authorizePeer(context.Background(), "gpu", raw); st != 200 || err != nil || cloudCalls != 1 {
		t.Fatalf("cached access: %d %v, %d calls", st, err, cloudCalls)
	}
	if validGrant(raw, "gpu", a.ident, a.snap, claims.Expires) || validGrant(raw, "other", a.ident, a.snap, now.Unix()) {
		t.Fatal("expired or wrong-resource grant authorized")
	}
	for _, change := range []func(*grantClaims){
		func(c *grantClaims) { c.Audience = "other" }, func(c *grantClaims) { c.Issuer = "https://other.example" },
		func(c *grantClaims) { c.OwnerVersion++ }, func(c *grantClaims) { c.Team = "another" }, func(c *grantClaims) { c.Subject = "" },
		func(c *grantClaims) { c.Expires++ }, func(c *grantClaims) { c.Issued++ },
	} {
		c := claims
		change(&c)
		if validGrant(fixtureGrant(c, a.ident.Token), "gpu", a.ident, a.snap, now.Unix()) {
			t.Fatal("out-of-scope grant accepted")
		}
	}
	if validGrant(fixtureGrant(claims, "wrong-key"), "gpu", a.ident, a.snap, now.Unix()) {
		t.Fatal("wrong signing key")
	}
	a.seen = now.Add(-maxGrantAge)
	if st, _ := a.authorizePeer(context.Background(), "gpu", raw); st != 403 {
		t.Fatal("stale host membership")
	}
	if a.peerGrantFreshLocked(Peer{TicketExpiresAt: claims.Expires}) {
		t.Fatal("stale caller membership")
	}
	a.jsonClient.Transport = transportFunc(func(*http.Request) (*http.Response, error) { return respond(401, "{}"), nil })
	_ = a.refreshSnapshot(context.Background())
	if a.ident.Token != "" || a.snap.Team.ID != "" {
		t.Fatal("revoked enrollment retained")
	}
}
