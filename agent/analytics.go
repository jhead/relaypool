package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const historyLimit = 50000
const reportLimit = 10000

type routeAttempt struct {
	Resource string `json:"resource"`
	Model    string `json:"model"`
	Status   int    `json:"status"`
	Reason   string `json:"reason"`
	Duration int64  `json:"duration_ms"`
}

type metricEvent struct {
	ID       string         `json:"id"`
	Started  time.Time      `json:"started_at"`
	Role     string         `json:"role"`
	Pool     string         `json:"pool"`
	Model    string         `json:"model"`
	Resource string         `json:"resource"`
	Status   string         `json:"status"`
	HTTP     int            `json:"http_status"`
	Duration int64          `json:"duration_ms"`
	TTFT     *int64         `json:"ttft_ms"`
	Input    *int64         `json:"input_tokens"`
	Output   *int64         `json:"output_tokens"`
	Cost     *float64       `json:"cost_usd"`
	Attempts []routeAttempt `json:"attempts"`
}

type ledgerEntry struct {
	Sequence int64       `json:"sequence"`
	Team     string      `json:"team,omitempty"`
	Identity string      `json:"identity,omitempty"`
	Event    metricEvent `json:"event"`
}

type metricsStore struct {
	mu           sync.Mutex
	dir          string
	rows         []ledgerEntry
	next, cursor int64
	discarded    int
	lastPrune    time.Time
	lastUpload   *time.Time
	uploadError  string
}

func (s *metricsStore) trim(now time.Time) {
	previous := len(s.rows)
	cut := now.Add(-30 * 24 * time.Hour)
	rows := s.rows[:0]
	for _, row := range s.rows {
		if !row.Event.Started.Before(cut) {
			rows = append(rows, row)
		}
	}
	clear(s.rows[len(rows):])
	if len(rows) > historyLimit {
		rows = rows[len(rows)-historyLimit:]
	}
	s.rows = rows
	s.discarded += previous - len(rows)
	s.lastPrune = now
}

func openMetrics(dir string) (*metricsStore, error) {
	s := &metricsStore{dir: dir}
	if err := readData(dir, "analytics-cursor.json", &s.cursor); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	s.next = s.cursor
	f, err := os.OpenFile(filepath.Join(dir, "analytics.ndjson"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := bufio.NewReader(f)
	var offset int64
	for {
		line, readErr := reader.ReadBytes('\n')
		if readErr == io.EOF {
			// A process that lost power during append can leave one partial final record.
			if len(line) > 0 {
				if err = f.Truncate(offset); err != nil {
					return nil, err
				}
			}
			break
		}
		if readErr != nil {
			return nil, readErr
		}
		var row ledgerEntry
		if err = json.Unmarshal(line, &row); err != nil {
			return nil, fmt.Errorf("invalid analytics record: %w", err)
		}
		if row.Sequence > s.next {
			s.next = row.Sequence
		}
		s.rows = append(s.rows, row)
		offset += int64(len(line))
	}
	s.trim(time.Now())
	if s.discarded > 0 {
		if err = s.compact(); err != nil {
			return nil, err
		}
	}
	return s, nil
}
func (s *metricsStore) compact() error {
	f, err := os.CreateTemp(s.dir, ".analytics-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	b := bufio.NewWriter(f)
	enc := json.NewEncoder(b)
	for _, row := range s.rows {
		if err = enc.Encode(row); err != nil {
			f.Close()
			return err
		}
	}
	if err = b.Flush(); err == nil {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if err = os.Rename(f.Name(), filepath.Join(s.dir, "analytics.ndjson")); err != nil {
		return err
	}
	s.discarded = 0
	return nil
}
func (s *metricsStore) append(row ledgerEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row.Sequence = s.next + 1
	payload, err := json.Marshal(row)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "analytics.ndjson"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(payload, '\n'))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	s.next = row.Sequence
	s.rows = append(s.rows, row)
	if len(s.rows) > historyLimit {
		s.rows[0] = ledgerEntry{}
		s.rows = s.rows[1:]
		s.discarded++
	}
	if time.Since(s.lastPrune) > time.Hour {
		s.trim(time.Now())
	}
	if s.discarded >= 512 {
		return s.compact()
	}
	return nil
}
func identityTag(id Identity) string {
	if id.Token == "" {
		return ""
	}
	h := sha256.Sum256([]byte(id.URL + "\x00" + id.Token))
	return hex.EncodeToString(h[:])
}

type requestTrace struct {
	agent                          *Agent
	event                          metricEvent
	team, identity                 string
	start, attemptStart            time.Time
	active, streamError, delivered bool
}

func (a *Agent) beginTrace(pool, direct string) *requestTrace {
	start := time.Now()
	role := "client"
	if direct != "" {
		role = "contributor"
		pool = ""
	}
	if !idPattern.MatchString(pool) {
		pool = ""
	}
	a.mu.RLock()
	team, identity := "", ""
	if a.cfg.ShareAnalytics {
		team, identity = a.snap.Team.ID, identityTag(a.ident)
	}
	a.mu.RUnlock()
	return &requestTrace{agent: a, team: team, identity: identity, start: start, event: metricEvent{ID: randomID(16), Started: start.UTC().Truncate(time.Millisecond), Pool: pool, Role: role, Attempts: []routeAttempt{}}}
}
func metricLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, s)
}
func (t *requestTrace) startAttempt(peer Peer) {
	peer.Name = metricLabel(peer.Name)
	peer.Model = metricLabel(peer.Model)
	if t.active {
		t.endAttempt(0, "interrupted")
	}
	// Preserve the earliest route decisions and the actual final backend.
	if len(t.event.Attempts) >= 32 {
		t.event.Attempts = t.event.Attempts[:31]
	}
	t.event.Attempts = append(t.event.Attempts, routeAttempt{Resource: peer.Name, Model: peer.Model})
	t.event.Resource = peer.Name
	t.event.Model = peer.Model
	t.active = true
	t.attemptStart = time.Now()
}
func (t *requestTrace) endAttempt(status int, reason string) {
	if !t.active {
		return
	}
	switch reason {
	case "completed", "capacity", "upstream", "unavailable", "cancelled", "interrupted", "rejected":
	default:
		reason = "upstream"
	}
	at := &t.event.Attempts[len(t.event.Attempts)-1]
	at.Status = status
	at.Reason = reason
	at.Duration = time.Since(t.attemptStart).Milliseconds()
	t.active = false
}
func (t *requestTrace) skip(peer Peer, reason string) {
	t.startAttempt(peer)
	t.endAttempt(429, reason)
}
func (t *requestTrace) response(status int) { t.event.HTTP = status }

func (t *requestTrace) cancel(status int) string {
	t.response(status)
	t.event.Status = "cancelled"
	t.endAttempt(status, "cancelled")
	return "cancelled"
}

// Classify the attempt, metrics and live workload together. A client may close
// immediately after the last event, before the upstream HTTP body reaches EOF.
func (t *requestTrace) complete(status int, copyErr, ctxErr error) string {
	t.response(status)
	switch {
	case t.streamError || status < 200 || status >= 300:
		t.event.Status = "error"
		t.endAttempt(status, "upstream")
		return "failed"
	case copyErr == nil || t.delivered:
		t.event.Status = "success"
		t.endAttempt(status, "completed")
		return "completed"
	case ctxErr != nil:
		return t.cancel(status)
	default:
		t.event.Status = "error"
		t.endAttempt(status, "interrupted")
		return "failed"
	}
}

type traceWriter struct {
	http.ResponseWriter
	trace *requestTrace
}

func (w *traceWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *traceWriter) WriteHeader(status int) {
	w.trace.response(status)
	w.ResponseWriter.WriteHeader(status)
}
func (t *requestTrace) writer(w http.ResponseWriter) http.ResponseWriter { return &traceWriter{w, t} }
func (t *requestTrace) finish() {
	if t.agent.metrics == nil {
		return
	}
	t.event.Duration = time.Since(t.start).Milliseconds()
	if t.event.Status == "" {
		if t.event.HTTP == 0 {
			t.cancel(499)
		} else {
			t.complete(t.event.HTTP, nil, nil)
		}
	}
	if err := t.agent.metrics.append(ledgerEntry{Team: t.team, Identity: t.identity, Event: t.event}); err != nil {
		log.Printf("could not persist request metrics: %v", err)
	}
}

// Observe only usage, completion, error presence and first generated delta. Response text never enters the ledger.
type usageReader struct {
	io.ReadCloser
	trace                             *requestTrace
	stream, discard                   bool
	multiChoice, pendingEnd, terminal bool
	buf                               []byte
}

func (t *requestTrace) observe(body io.ReadCloser, ct string) *usageReader {
	return &usageReader{ReadCloser: body, trace: t, stream: strings.HasPrefix(ct, "text/event-stream")}
}
func (s *usageReader) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if s.stream {
		s.feedLines(p[:n])
		if err == io.EOF && len(s.buf) > 0 && !s.discard {
			s.line(s.buf)
		}
	} else if !s.discard {
		if len(s.buf)+n > 1024*1024 {
			s.buf = nil
			s.discard = true
		} else {
			s.buf = append(s.buf, p[:n]...)
			if err == io.EOF {
				s.sample(s.buf)
			}
		}
	}
	return n, err
}
func (s *usageReader) feedLines(data []byte) {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		end := len(data)
		if i >= 0 {
			end = i
		}
		if !s.discard {
			if len(s.buf)+end > 128*1024 {
				s.buf = nil
				s.discard = true
			} else {
				s.buf = append(s.buf, data[:end]...)
			}
		}
		if i < 0 {
			return
		}
		if !s.discard {
			s.line(s.buf)
		}
		s.buf = s.buf[:0]
		s.discard = false
		data = data[i+1:]
	}
}
func (s *usageReader) line(b []byte) {
	// SSE dispatches an event only on the terminating blank line.
	if len(bytes.TrimSuffix(b, []byte("\r"))) == 0 {
		if s.pendingEnd {
			s.terminal = true
		}
		return
	}
	if bytes.HasPrefix(b, []byte("data:")) {
		data := bytes.TrimSpace(b[5:])
		if bytes.Equal(data, []byte("[DONE]")) {
			s.pendingEnd = true
			return
		}
		s.sample(data)
	}
}

type reportedUsage struct {
	Input          *int64   `json:"prompt_tokens"`
	Output         *int64   `json:"completion_tokens"`
	ResponseInput  *int64   `json:"input_tokens"`
	ResponseOutput *int64   `json:"output_tokens"`
	Cost           *float64 `json:"cost"`
}

func (s *usageReader) sample(b []byte) {
	var v struct {
		Error    json.RawMessage `json:"error"`
		Usage    *reportedUsage  `json:"usage"`
		Type     string          `json:"type"`
		Status   string          `json:"status"`
		Response *struct {
			Usage *reportedUsage `json:"usage"`
		} `json:"response"`
		Choices []struct {
			Finish string `json:"finish_reason"`
			Delta  struct {
				Content   string            `json:"content"`
				Reasoning string            `json:"reasoning"`
				Tools     []json.RawMessage `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &v) != nil {
		return
	}
	switch v.Type {
	case "response.failed", "error":
		s.trace.streamError = true
		s.pendingEnd = true
	case "response.completed", "response.incomplete":
		s.pendingEnd = true
	case "response.output_text.delta", "response.function_call_arguments.delta", "response.reasoning_summary_text.delta", "response.refusal.delta":
		if s.stream && s.trace.event.TTFT == nil {
			d := time.Since(s.trace.start).Milliseconds()
			s.trace.event.TTFT = &d
		}
	}
	if v.Response != nil && v.Response.Usage != nil {
		v.Usage = v.Response.Usage
	}
	if v.Status == "failed" || len(v.Error) > 0 && string(v.Error) != "null" {
		s.trace.streamError = true
	}
	for _, choice := range v.Choices {
		switch choice.Finish {
		case "error":
			s.trace.streamError = true
		case "stop", "length", "tool_calls", "function_call", "content_filter":
			// For n>1 a single finished choice does not end the stream.
			if s.stream && !s.multiChoice && len(v.Choices) == 1 {
				s.pendingEnd = true
			}
		}
	}
	if s.stream && s.trace.event.TTFT == nil {
		for _, c := range v.Choices {
			if c.Delta.Content != "" || c.Delta.Reasoning != "" || len(c.Delta.Tools) > 0 {
				d := time.Since(s.trace.start).Milliseconds()
				s.trace.event.TTFT = &d
				break
			}
		}
	}
	if u := v.Usage; u != nil {
		if u.Input == nil {
			u.Input = u.ResponseInput
		}
		if u.Output == nil {
			u.Output = u.ResponseOutput
		}
		if u.Input != nil && *u.Input >= 0 && *u.Input <= 1e9 {
			s.trace.event.Input = u.Input
		}
		if u.Output != nil && *u.Output >= 0 && *u.Output <= 1e9 {
			s.trace.event.Output = u.Output
		}
		if u.Cost != nil && *u.Cost >= 0 && *u.Cost <= 1e6 {
			s.trace.event.Cost = u.Cost
		}
	}
}

type analyticsFilter struct {
	hours                              int
	scope, role, pool, model, resource string
}

func readFilter(v url.Values) (analyticsFilter, error) {
	f := analyticsFilter{hours: 24, scope: v.Get("scope"), role: v.Get("role"), pool: v.Get("pool"), model: v.Get("model"), resource: v.Get("resource")}
	if f.scope == "" {
		f.scope = "local"
	}
	if f.role == "" {
		f.role = "client"
	}
	if s := v.Get("hours"); s != "" {
		h, err := strconv.Atoi(s)
		if err != nil {
			return f, err
		}
		f.hours = h
	}
	if f.hours < 1 || f.hours > 720 || (f.scope != "local" && f.scope != "team") || (f.role != "client" && f.role != "contributor") || f.scope == "team" && f.role != "client" {
		return f, errors.New("invalid scope, role or time range")
	}
	return f, nil
}

type metricSummary struct {
	Throughput        *float64 `json:"output_tokens_per_second"`
	ThroughputSamples int      `json:"throughput_samples"`
	Requests          int      `json:"requests"`
	Succeeded         int      `json:"succeeded"`
	Failed            int      `json:"failed"`
	Cancelled         int      `json:"cancelled"`
	Fallbacks         int      `json:"fallback_requests"`
	Busy              int      `json:"busy_skips"`
	Input             int64    `json:"input_tokens"`
	Output            int64    `json:"output_tokens"`
	UsageSamples      int      `json:"usage_samples"`
	Cost              float64  `json:"cost_usd"`
	CostSamples       int      `json:"cost_samples"`
	P50               *int64   `json:"latency_p50_ms"`
	P95               *int64   `json:"latency_p95_ms"`
	First50           *int64   `json:"ttft_p50_ms"`
	First95           *int64   `json:"ttft_p95_ms"`
	FirstSamples      int      `json:"ttft_samples"`
	InputSamples      int      `json:"input_samples"`
	OutputSamples     int      `json:"output_samples"`
}
type seriesPoint struct {
	Start    time.Time `json:"start"`
	Requests int       `json:"requests"`
	Failed   int       `json:"failed"`
	Output   int64     `json:"output_tokens"`
}
type reportGroup struct {
	Name          string `json:"name"`
	Requests      int    `json:"requests"`
	Failed        int    `json:"failed"`
	Output        int64  `json:"output_tokens"`
	P95           *int64 `json:"latency_p95_ms"`
	durations     []int64
	OutputSamples int `json:"output_samples"`
}
type analyticsReport struct {
	Scope      string        `json:"scope"`
	Hours      int           `json:"hours"`
	Summary    metricSummary `json:"summary"`
	Series     []seriesPoint `json:"series"`
	ByPool     []reportGroup `json:"by_pool"`
	ByModel    []reportGroup `json:"by_model"`
	ByResource []reportGroup `json:"by_resource"`
	Recent     []metricEvent `json:"recent"`
	Truncated  bool          `json:"truncated"`
}

func quantile(sorted []int64, p float64) *int64 {
	if len(sorted) == 0 {
		return nil
	}
	v := sorted[int(math.Ceil(p*float64(len(sorted))))-1]
	return &v
}
func groupName(s string) string {
	if s == "" {
		return "(unassigned)"
	}
	return s
}
func groupRow(groups map[string]*reportGroup, key string, e metricEvent) {
	key = groupName(key)
	g := groups[key]
	if g == nil {
		g = &reportGroup{Name: key}
		groups[key] = g
	}
	g.Requests++
	if e.Status == "error" {
		g.Failed++
	}
	if e.Output != nil {
		g.OutputSamples++
		g.Output += *e.Output
	}
	g.durations = append(g.durations, e.Duration)
}
func groupList(groups map[string]*reportGroup) []reportGroup {
	items := make([]reportGroup, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.durations, func(i, j int) bool { return g.durations[i] < g.durations[j] })
		g.P95 = quantile(g.durations, .95)
		g.durations = nil
		items = append(items, *g)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Requests == items[j].Requests {
			return items[i].Name < items[j].Name
		}
		return items[i].Requests > items[j].Requests
	})
	if len(items) > 100 {
		items = items[:100]
	}
	return items
}
func (s *metricsStore) report(f analyticsFilter, now time.Time) analyticsReport {
	cut := now.UTC().Add(-time.Duration(f.hours) * time.Hour)
	count := 24
	if f.hours == 720 {
		count = 30
	}
	step := now.Sub(cut) / time.Duration(count)
	r := analyticsReport{Hours: f.hours, Scope: "local", Series: make([]seriesPoint, count), Recent: []metricEvent{}}
	for i := range r.Series {
		r.Series[i].Start = cut.Add(time.Duration(i) * step)
	}
	var selected []metricEvent
	s.mu.Lock()
	for _, row := range s.rows {
		e := row.Event
		if e.Started.Before(cut) || e.Started.After(now) || e.Role != f.role ||
			f.pool != "" && groupName(e.Pool) != f.pool || f.model != "" && groupName(e.Model) != f.model || f.resource != "" && groupName(e.Resource) != f.resource {
			continue
		}
		selected = append(selected, e)
	}
	s.mu.Unlock()
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].Started.After(selected[j].Started) })
	if len(selected) > reportLimit {
		selected = selected[:reportLimit]
		r.Truncated = true
	}
	pools, models, resources := map[string]*reportGroup{}, map[string]*reportGroup{}, map[string]*reportGroup{}
	var lat, ttft []int64
	var decodeTokens, decodeMillis int64
	for _, e := range selected {
		m := &r.Summary
		if e.Status == "success" && e.Output != nil && *e.Output > 1 && e.TTFT != nil && e.Duration > *e.TTFT {
			decodeTokens += *e.Output - 1
			decodeMillis += e.Duration - *e.TTFT
			m.ThroughputSamples++
		}
		m.Requests++
		idx := int(e.Started.Sub(cut) / step)
		if idx >= count {
			idx = count - 1
		}
		b := &r.Series[idx]
		b.Requests++
		switch e.Status {
		case "success":
			m.Succeeded++
		case "error":
			m.Failed++
			b.Failed++
		case "cancelled":
			m.Cancelled++
		}
		if len(e.Attempts) > 1 {
			m.Fallbacks++
		}
		for _, a := range e.Attempts {
			if a.Reason == "capacity" {
				m.Busy++
			}
		}
		lat = append(lat, e.Duration)
		if e.TTFT != nil {
			ttft = append(ttft, *e.TTFT)
		}
		if e.Input != nil || e.Output != nil {
			m.UsageSamples++
		}
		if e.Input != nil {
			m.InputSamples++
			m.Input += *e.Input
		}
		if e.Output != nil {
			m.OutputSamples++
			m.Output += *e.Output
			b.Output += *e.Output
		}
		if e.Cost != nil {
			m.CostSamples++
			m.Cost += *e.Cost
		}
		groupRow(pools, e.Pool, e)
		groupRow(models, e.Model, e)
		groupRow(resources, e.Resource, e)
		if len(r.Recent) < 60 {
			r.Recent = append(r.Recent, e)
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	sort.Slice(ttft, func(i, j int) bool { return ttft[i] < ttft[j] })
	r.Summary.P50 = quantile(lat, .50)
	r.Summary.P95 = quantile(lat, .95)
	r.Summary.First50 = quantile(ttft, .50)
	r.Summary.First95 = quantile(ttft, .95)
	r.Summary.FirstSamples = len(ttft)
	if decodeMillis > 0 {
		rate := float64(decodeTokens) * 1000 / float64(decodeMillis)
		r.Summary.Throughput = &rate
	}
	r.ByPool = groupList(pools)
	r.ByModel = groupList(models)
	r.ByResource = groupList(resources)
	return r
}
func (a *Agent) serveAnalytics(w http.ResponseWriter, r *http.Request) {
	f, e := readFilter(r.URL.Query())
	if e != nil {
		reject(w, 400, e.Error())
		return
	}
	if f.scope == "local" {
		if a.metrics == nil {
			reject(w, 503, "analytics store unavailable")
			return
		}
		send(w, 200, a.metrics.report(f, time.Now()))
		return
	}
	query := url.Values{"hours": {strconv.Itoa(f.hours)}}
	for k, v := range map[string]string{"pool": f.pool, "resource": f.resource, "model": f.model} {
		if v != "" {
			query.Set(k, v)
		}
	}
	var report map[string]json.RawMessage
	st, e := a.cloud(r.Context(), "/v1/analytics?"+query.Encode(), nil, &report)
	if e != nil {
		if st < 400 || st > 599 {
			st = 503
		}
		reject(w, st, "team analytics unavailable: "+e.Error())
		return
	}
	report["sync"], _ = json.Marshal(a.uploadStatus())
	send(w, 200, report)
}

func (s *metricsStore) batch(team, identity string) ([]metricEvent, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]metricEvent, 0, 30)
	next := s.cursor
	size := 0
	first := sort.Search(len(s.rows), func(i int) bool { return s.rows[i].Sequence > s.cursor })
	for _, row := range s.rows[first:] {
		if row.Team == team && row.Identity == identity && row.Event.Role == "client" && time.Since(row.Event.Started) < 30*24*time.Hour {
			payload, _ := json.Marshal(row.Event)
			if len(rows) > 0 && size+len(payload) > 54000 {
				break
			}
			rows = append(rows, row.Event)
			size += len(payload)
		}
		next = row.Sequence
		if len(rows) >= 30 {
			break
		}
	}
	return rows, next
}
func (a *Agent) syncMetrics(ctx context.Context) error {
	if a.metrics == nil {
		return nil
	}
	a.mu.RLock()
	team, id := a.snap.Team.ID, a.ident
	valid := a.cfg.ShareAnalytics && id.URL == a.cfg.ControlURL
	a.mu.RUnlock()
	if !valid || id.Token == "" || team == "" {
		return nil
	}
	for batch := 0; batch < 8; batch++ {
		events, seq := a.metrics.batch(team, identityTag(id))
		if len(events) > 0 {
			_, e := callJSON(ctx, a.jsonClient, "POST", strings.TrimRight(id.URL, "/")+"/v1/telemetry", id.Token, map[string]any{"team_id": team, "events": events}, nil)
			if e != nil {
				return e
			}
		}
		s := a.metrics
		s.mu.Lock()
		if seq <= s.cursor {
			s.mu.Unlock()
			break
		}
		e := saveData(s.dir, "analytics-cursor.json", seq)
		if e == nil {
			if len(events) > 0 {
				now := time.Now().UTC()
				s.lastUpload = &now
			}
			s.uploadError = ""
			s.cursor = seq
		}
		s.mu.Unlock()
		if e != nil {
			return e
		}
	}
	return nil
}
func (a *Agent) metricsSyncLoop() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(a.ctx, 12*time.Second)
			err := a.syncMetrics(ctx)
			if a.metrics != nil {
				a.metrics.mu.Lock()
				if err != nil {
					a.metrics.uploadError = err.Error()
				} else {
					a.metrics.uploadError = ""
				}
				a.metrics.mu.Unlock()
			}
			cancel()
			if a.metrics != nil {
				a.metrics.mu.Lock()
				if time.Since(a.metrics.lastPrune) > time.Hour {
					a.metrics.trim(time.Now())
					if a.metrics.discarded > 0 {
						_ = a.metrics.compact()
					}
				}
				a.metrics.mu.Unlock()
			}
		}
	}
}

type uploadState struct {
	Enabled bool       `json:"enabled"`
	Pending int        `json:"pending"`
	Last    *time.Time `json:"last_upload_at,omitempty"`
	Error   string     `json:"error,omitempty"`
}

func (a *Agent) uploadStatus() uploadState {
	a.mu.RLock()
	enabled := a.cfg.ShareAnalytics
	identity := identityTag(a.ident)
	team := a.snap.Team.ID
	a.mu.RUnlock()
	result := uploadState{Enabled: enabled}
	if a.metrics == nil {
		return result
	}
	s := a.metrics
	s.mu.Lock()
	defer s.mu.Unlock()
	result.Last = s.lastUpload
	result.Error = s.uploadError
	if enabled {
		first := sort.Search(len(s.rows), func(i int) bool { return s.rows[i].Sequence > s.cursor })
		for _, row := range s.rows[first:] {
			if row.Identity == identity && row.Team == team && row.Event.Role == "client" && row.Team != "" {
				result.Pending++
			}
		}
	}
	return result
}
