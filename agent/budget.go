package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The upstream price ceilings use dollars per million tokens. The ledger
// stores whole microdollars, rounding every reservation up.
type priceQuote struct {
	Tag                        string
	Prompt, Completion, Amount int64
	Output                     int
}

var catalogID = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9][A-Za-z0-9._-]*$`)

type offer struct {
	Tag        string                     `json:"tag"`
	Context    int64                      `json:"context_length"`
	MaxOutput  int                        `json:"max_completion_tokens"`
	Pricing    map[string]json.RawMessage `json:"pricing"`
	Parameters []string                   `json:"supported_parameters"`
}

func price(raw json.RawMessage) (int64, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, false
	}
	// Preserve decimal precision, including the exponent form used by some prices.
	if len(s) > 32 {
		return 0, false
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(value) || value < 0 || value > 0.001 || value > 0 && value < 1e-24 {
		return 0, false
	}
	if value == 0 {
		for _, r := range s {
			if r >= '1' && r <= '9' {
				return 0, false
			}
		}
		return 0, true
	}
	rat, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, false
	}
	rat.Mul(rat, big.NewRat(1000000000000, 1))
	ceil, rem := new(big.Int), new(big.Int)
	ceil.QuoRem(rat.Num(), rat.Denom(), rem)
	if rem.Sign() > 0 {
		ceil.Add(ceil, big.NewInt(1))
	}
	return ceil.Int64(), true
}
func (o offer) outputLimit() int {
	if o.Context <= 0 || o.Context > 16000000 || o.MaxOutput < 0 {
		return 0
	}
	if o.MaxOutput > 0 {
		return min(o.MaxOutput, int(o.Context))
	}
	return int(o.Context)
}

type outputLimitError string

func (e outputLimitError) Error() string { return string(e) }

func quoteEndpoint(o offer, output int) (priceQuote, bool) {
	q := priceQuote{Tag: o.Tag, Output: output}
	if o.Tag == "" || output <= 0 || output > o.outputLimit() {
		return q, false
	}
	var ok bool
	q.Prompt, ok = price(o.Pricing["prompt"])
	if !ok {
		return q, false
	}
	q.Completion, ok = price(o.Pricing["completion"])
	if !ok {
		return q, false
	}
	supportsMax := false
	for _, p := range o.Parameters {
		if p == "max_tokens" {
			supportsMax = true
		}
	}
	if !supportsMax {
		return q, false
	}
	for k, raw := range o.Pricing {
		if k == "discount" {
			var d float64
			if string(raw) == "null" || json.Unmarshal(raw, &d) != nil || d < 0 {
				return q, false
			}
			continue
		}
		n, ok := price(raw)
		if !ok {
			return q, false
		}
		switch k {
		case "prompt", "completion":
		case "input_cache_read":
			if n > q.Prompt {
				return q, false
			}
		default:
			if n != 0 {
				return q, false
			}
		}
	}
	q.Amount = (o.Context*q.Prompt + int64(output)*q.Completion + 999999) / 1000000
	return q, true
}
func (a *Agent) quote(ctx context.Context, r Resource, key string, body map[string]json.RawMessage) (priceQuote, error) {
	if !catalogID.MatchString(r.Model) {
		return priceQuote{}, errors.New("use a fixed OpenRouter author/model ID")
	}
	output := 1024
	explicit := false
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		raw := body[field]
		if raw == nil || string(raw) == "null" {
			continue
		}
		if explicit {
			return priceQuote{}, outputLimitError("set only one output token limit")
		}
		if json.Unmarshal(raw, &output) != nil || output < 1 {
			return priceQuote{}, outputLimitError(field + " must be a positive integer")
		}
		explicit = true
	}
	var catalog struct {
		Data struct {
			ID        string  `json:"id"`
			Endpoints []offer `json:"endpoints"`
		} `json:"data"`
	}
	_, e := callJSON(ctx, a.jsonClient, "GET", "https://openrouter.ai/api/v1/models/"+r.Model+"/endpoints", key, nil, &catalog)
	if e != nil || catalog.Data.ID != r.Model {
		return priceQuote{}, errors.New("could not verify the OpenRouter model and pricing")
	}
	// Tool and reasoning support can differ between endpoints for the same model.
	var required []string
	for _, key := range []string{"tools", "tool_choice", "parallel_tool_calls"} {
		if body[key] != nil {
			required = append(required, key)
		}
	}
	if body["reasoning_effort"] != nil {
		required = append(required, "reasoning")
	}
	var selected priceQuote
	largestLimit := 0
	tags := map[string]int{}
	for _, o := range catalog.Data.Endpoints {
		tags[o.Tag]++
	}
	for _, o := range catalog.Data.Endpoints {
		// A bare provider selector also matches its variants. Exclude ambiguous selectors.
		ambiguous := false
		for tag := range tags {
			if strings.HasPrefix(tag, o.Tag+"/") {
				ambiguous = true
				break
			}
		}
		if tags[o.Tag] != 1 || ambiguous {
			continue
		}
		supports := true
		for _, param := range required {
			if !slices.Contains(o.Parameters, param) {
				supports = false
				break
			}
		}
		if !supports {
			continue
		}
		limit := o.outputLimit()
		q, ok := quoteEndpoint(o, min(output, limit))
		if !ok {
			continue
		}
		largestLimit = max(largestLimit, limit)
		if explicit && output > limit {
			continue
		}
		if selected.Tag == "" || q.Amount < selected.Amount {
			selected = q
		}
	}
	if selected.Tag == "" {
		if explicit && largestLimit > 0 && output > largestLimit {
			return selected, outputLimitError(fmt.Sprintf("requested %d output tokens for %s; eligible OpenRouter endpoints allow up to %d", output, r.Model, largestLimit))
		}
		if len(required) > 0 {
			return selected, errors.New("no eligible OpenRouter endpoint with bounded pricing supports " + strings.Join(required, ", "))
		}
		return selected, errors.New("no uniquely pinnable text endpoint with bounded pricing")
	}
	return selected, nil
}
func (q priceQuote) apply(body map[string]json.RawMessage) {
	// Translate the validated scalar only on the final OpenRouter hop.
	if effort := body["reasoning_effort"]; effort != nil {
		body["reasoning"], _ = json.Marshal(map[string]json.RawMessage{"effort": effort})
		delete(body, "reasoning_effort")
	}
	delete(body, "max_completion_tokens")
	body["max_tokens"], _ = json.Marshal(q.Output)
	body["provider"], _ = json.Marshal(map[string]any{"only": []string{q.Tag}, "allow_fallbacks": false, "require_parameters": true, "max_price": map[string]float64{"prompt": float64(q.Prompt) / 1e6, "completion": float64(q.Completion) / 1e6, "request": 0, "image": 0}})
	body["plugins"] = json.RawMessage("[]")
}

type spendDay map[string]int64

// Keep a rolling 32 days of reservations, including interrupted/uncertain
// deliveries. A month boundary or daemon crash cannot free an in-flight charge.
func (a *Agent) reserveSpend(r Resource, key string, amount int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	today := time.Now().UTC()
	cut := today.AddDate(0, 0, -32).Format("2006-01-02")
	day := today.Format("2006-01-02")
	cap := int64(math.Floor(r.MonthlyUSD * 1e6))
	keys := []string{"resource-" + r.ID, keyScope(key)}
	next := map[string]spendDay{}
	for d, line := range a.spend {
		if d >= cut {
			copy := spendDay{}
			for k, v := range line {
				if v < 0 || v > 1e15 {
					return errors.New("invalid spend ledger")
				}
				copy[k] = v
			}
			next[d] = copy
		}
	}
	if next[day] == nil {
		next[day] = spendDay{}
	}
	for _, k := range keys {
		total := amount
		for _, line := range next {
			total += line[k]
		}
		if total > cap {
			return errors.New("local spend reservation limit reached")
		}
		next[day][k] += amount
	}
	if e := saveData(a.dir, "spend.json", next); e != nil {
		return errors.New("could not persist spend reservation")
	}
	a.spend = next
	return nil
}
