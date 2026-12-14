package main

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestOpenRouterSettlement(t *testing.T) {
	a := testAgent(t)
	t.Setenv("TEST_BUDGET_KEY", "dedicated")
	r := Resource{ID: "cloud", Name: "Cloud", Kind: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: "test/chat", RPM: 10000, KeyEnv: "TEST_BUDGET_KEY", MonthlyUSD: 10}
	a.cfg.Resources = []Resource{r}
	day := time.Now().UTC().Format(time.DateOnly)
	scope := keyScope("dedicated")
	old := map[string]spendDay{day: {"resource-cloud": 9988038, scope: 9988038}}
	if err := saveData(a.dir, "spend.json", old); err != nil {
		t.Fatal(err)
	}
	if err := readData(a.dir, "spend.json", &a.spend); err != nil {
		t.Fatal(err)
	}
	// Reproduce a key with $0.598 used and only $0.011962 left under v1.
	credit := `{"data":{"limit":10,"limit_remaining":9.402,"limit_reset":null}}`
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/v1/key" {
			return respond(200, credit), nil
		}
		return respond(200, `{"data":{"id":"test/chat","endpoints":[{"tag":"provider","context_length":1000000,"pricing":{"prompt":"0.000001","completion":"0"},"supported_parameters":["max_tokens"]}]}}`), nil
	})
	calls := 0
	code := 200
	a.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		p := a.peersLocked()[0]
		if p.ReservedUSD != 1 || p.KeyUsedUSD == nil || *p.KeyUsedUSD != 0.598 {
			t.Fatalf("unexpected live status %+v", p)
		}
		if code != 200 {
			return respond(code, "{}"), nil
		}
		if calls%2 == 0 {
			resp := respond(200, "data: {\"choices\":[],\"usage\":{\"cost\":0.00058564}}\n\ndata: [DONE]\n\n")
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		}
		return respond(200, `{"usage":{"cost":0.002}}`), nil
	})
	call := func(want int) string {
		w := localCall(a, "POST", "/v1/chat/completions", `{"model":"test/chat","messages":[{"role":"user","content":"hi"}]}`, "")
		if w.Code != want {
			t.Fatalf("want %d got %d %s", want, w.Code, w.Body.String())
		}
		return w.Header().Get("X-RelayPool-Reason")
	}
	for i := 0; i < 20; i++ {
		call(200)
	}
	code = 429
	if call(429) == "budget" {
		t.Fatal("provider rejection labeled local")
	}
	credit = `{"data":{"limit":10,"limit_remaining":0.8,"limit_reset":null}}`
	if call(429) != "budget" || calls != 21 {
		t.Fatalf("provider allowance bypassed, %d attempts", calls)
	}
	var disk spendLedger
	if err := readData(a.dir, "spend.json", &disk); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{scope, "resource-cloud"} {
		if paid, held := disk.totals(k, time.Now()); paid != 598000+10*(2000+586) || held != 0 {
			t.Fatalf("got paid=%d held=%d", paid, held)
		}
	}
}
func TestUncertainSpendRequiresRecheck(t *testing.T) {
	a := testAgent(t)
	r := Resource{ID: "one", MonthlyUSD: 10}
	c := keyCredit{remaining: 1500000}
	id, err := a.reserveSpend(r, "key", 1000000, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.reserveSpend(Resource{ID: "two", MonthlyUSD: 10}, "key", 600000, c); !errors.Is(err, errBudget) {
		t.Fatal("other resource bypassed key's pending hold")
	}
	now := time.Now().UTC()
	check := func(key string, when time.Time, paid, held int64) {
		t.Helper()
		if err := a.updateCredit(r, key, keyCredit{used: 2300, remaining: 1497700}, when); err != nil {
			t.Fatal(err)
		}
		p, h := a.spend.totals("resource-one", when)
		if p != paid || h != held {
			t.Fatalf("paid %d held %d", p, h)
		}
	}
	check("key", now.Add(time.Hour), 0, 1000000)
	a.settleSpend(id, nil)
	check("key", now.Add(time.Minute), 0, 1000000)
	check("other", now.Add(time.Hour), 0, 1000000)
	check("key", now.Add(time.Hour), 2300, 0)
	check("key", now.Add(time.Hour), 2300, 0)
}
func TestLegacyHoldsDoNotFollowRotatedKey(t *testing.T) {
	a := testAgent(t)
	now := time.Now().UTC()
	a.spend.Legacy[now.Format(time.DateOnly)] = spendDay{"resource-one": 9988038, keyScope("old"): 9988038}
	r := Resource{ID: "one", MonthlyUSD: 10}
	if err := a.updateCredit(r, "new", keyCredit{remaining: 10000000}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := a.reserveSpend(r, "new", 50000, keyCredit{remaining: 10000000}); !errors.Is(err, errBudget) {
		t.Fatal("key rotation erased hold")
	}
}
