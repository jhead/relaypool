package main

import (
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math"
	"time"
)

// Whole microdollars. Provider balance is a separate admission check, never
// added to the local total (it can already include the same completions).
type keyCredit struct {
	used, remaining int64
}

type spendDay map[string]int64
type spendHold struct {
	Resource, Key string
	Amount        int64
	Started       time.Time
	Recheck       time.Time
}
type spendLedger struct {
	Version int
	Paid    map[string]spendDay
	Holds   map[string]spendHold
	Legacy  map[string]spendDay
}

func newSpendLedger() spendLedger {
	return spendLedger{2, map[string]spendDay{}, map[string]spendHold{}, map[string]spendDay{}}
}

func (l *spendLedger) UnmarshalJSON(data []byte) error {
	type plain spendLedger
	var next plain
	if err := json.Unmarshal(data, &next); err != nil {
		return err
	}
	if next.Version == 0 {
		// v1 persisted only per-day upper bounds with no request IDs or costs.
		next = plain(newSpendLedger())
		if err := json.Unmarshal(data, &next.Legacy); err != nil {
			return err
		}
	}
	if next.Version != 2 || next.Paid == nil || next.Holds == nil || next.Legacy == nil {
		return errors.New("invalid spend ledger")
	}
	for _, days := range []map[string]spendDay{next.Paid, next.Legacy} {
		for day, line := range days {
			if _, err := time.Parse(time.DateOnly, day); err != nil || line == nil {
				return errors.New("invalid spend date")
			}
			for _, n := range line {
				if n < 0 || n > 1e15 {
					return errors.New("invalid spend amount")
				}
			}
		}
	}
	for _, h := range next.Holds {
		if h.Amount < 0 || h.Amount > 1e15 || h.Started.IsZero() || h.Resource == "" || h.Key == "" {
			return errors.New("invalid spend hold")
		}
	}
	*l = spendLedger(next)
	return nil
}

func spendCut(now time.Time) string { return now.UTC().AddDate(0, 0, -32).Format(time.DateOnly) }

func (l spendLedger) copyCurrent(now time.Time) spendLedger {
	next := newSpendLedger()
	cut := spendCut(now)
	for day, line := range l.Paid {
		if day >= cut {
			next.Paid[day] = maps.Clone(line)
		}
	}
	for day, line := range l.Legacy {
		if day >= cut {
			next.Legacy[day] = maps.Clone(line)
		}
	}
	for id, h := range l.Holds {
		if h.Started.UTC().Format(time.DateOnly) >= cut {
			next.Holds[id] = h
		}
	}
	return next
}
func (l spendLedger) totals(scope string, now time.Time) (paid, held int64) {
	cut := spendCut(now)
	for day, line := range l.Paid {
		if day >= cut {
			paid += line[scope]
		}
	}
	for day, line := range l.Legacy {
		if day >= cut {
			held += line[scope]
		}
	}
	for _, h := range l.Holds {
		if (h.Resource == scope || h.Key == scope) && h.Started.UTC().Format(time.DateOnly) >= cut {
			held += h.Amount
		}
	}
	return
}
func (l spendLedger) charge(h spendHold, amount int64) {
	day := h.Started.UTC().Format(time.DateOnly)
	if l.Paid[day] == nil {
		l.Paid[day] = spendDay{}
	}
	l.Paid[day][h.Key] += amount
	l.Paid[day][h.Resource] += amount
}

// Only match unambiguous v1 buckets. A rotated key must never clear the
// previous key's reservation just because the new balance is full.
func (l spendLedger) migrate(resource, key string, now time.Time) bool {
	var amount int64
	for _, line := range l.Legacy {
		if line[resource] == 0 && line[key] == 0 {
			continue
		}
		if line[resource] != line[key] || len(line) != 2 {
			continue
		}
		amount += line[key]
	}
	if amount == 0 {
		return false
	}
	for day, line := range l.Legacy {
		if line[key] > 0 && line[resource] == line[key] && len(line) == 2 {
			delete(l.Legacy, day)
		}
	}
	l.Holds[randomID(16)] = spendHold{resource, key, amount, now, now}
	return true
}

// A missing final usage frame can mean a billable disconnect. Keep the hold
// through the reporting grace period and until a fresh check of that same key.
// Active requests are never reconciled by a concurrent health probe.
func (a *Agent) updateCredit(r Resource, key string, credit keyCredit, checked time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	scope := keyScope(key)
	a.credits[scope] = credit
	next := a.spend.copyCurrent(checked)
	changed := next.migrate("resource-"+r.ID, scope, checked)
	paid, _ := next.totals(scope, checked)
	for id, h := range next.Holds {
		if h.Key != scope || h.Recheck.IsZero() || checked.Before(h.Recheck) {
			continue
		}
		amount := min(h.Amount, max(int64(0), credit.used-paid))
		next.charge(h, amount)
		paid += amount
		delete(next.Holds, id)
		changed = true
	}
	if changed {
		return a.saveSpendLocked(next)
	}
	return nil
}

func (a *Agent) saveSpendLocked(next spendLedger) error {
	if err := saveData(a.dir, "spend.json", next); err != nil {
		return errors.New("could not persist spend ledger")
	}
	a.spend = next
	return nil
}

var errBudget = errors.New("RelayPool budget limit reached: the maximum request cost exceeds the available allowance for this OpenRouter key or resource")

func (a *Agent) reserveSpend(r Resource, key string, amount int64, credit keyCredit) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UTC()
	next := a.spend.copyCurrent(now)
	h := spendHold{Resource: "resource-" + r.ID, Key: keyScope(key), Amount: amount, Started: now}
	limit := int64(math.Floor(r.MonthlyUSD * 1e6))
	for _, scope := range []string{h.Resource, h.Key} {
		paid, held := next.totals(scope, now)
		if amount < 0 || amount > limit-paid-held || scope == h.Key && amount > credit.remaining-held {
			return "", errBudget
		}
	}
	id := randomID(16)
	next.Holds[id] = h
	return id, a.saveSpendLocked(next)
}

// Called once the response has been consumed, including streaming usage.
// A failed disk write leaves the durable upper bound in place.
func (a *Agent) settleSpend(id string, cost *float64) {
	if id == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UTC()
	next := a.spend.copyCurrent(now)
	h, ok := next.Holds[id]
	if !ok {
		return
	}
	if cost != nil && *cost >= 0 && *cost <= 1e6 {
		next.charge(h, int64(math.Ceil(*cost*1e6)))
		delete(next.Holds, id)
	} else {
		h.Recheck = now.Add(5 * time.Minute)
		next.Holds[id] = h
	}
	if err := a.saveSpendLocked(next); err != nil {
		log.Print(err)
	}
}
