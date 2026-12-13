package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTracePrivacyUsageAndIncompleteWriteRecovery(t *testing.T) {
	a := testAgent(t)
	a.cfg.ControlURL = "https://test.example"
	a.ident = Identity{URL: a.cfg.ControlURL, Token: "private-device-credential"}
	a.snap.Team.ID = "team"
	trace := a.beginTrace("daily", "")
	trace.skip(Peer{Name: "Laptop", Model: "small"}, "capacity")
	trace.startAttempt(Peer{Name: "Desktop", Model: "large"})
	wire := "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"confidential completion\"}}]}\n\n" +
		"data: {\"usage\":{\"prompt_tokens\":0,\"completion_tokens\":7,\"cost\":0}}\n\ndata: [DONE]\n\n"
	body := trace.observe(io.NopCloser(strings.NewReader(wire)), "text/event-stream; charset=utf-8")
	buffer := make([]byte, 3)
	var out bytes.Buffer
	for {
		n, e := body.Read(buffer)
		out.Write(buffer[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	if out.String() != wire {
		t.Fatal("analytics changed the stream")
	}
	trace.complete(200, nil, nil)
	trace.finish()
	path := filepath.Join(a.dir, "analytics.ndjson")
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	for _, private := range []string{"private-device-credential", "confidential completion", `"team":"team"`} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatalf("persisted private field %q", private)
		}
	}
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	f.WriteString(`{"sequence":`)
	f.Close()
	store, e := openMetrics(a.dir)
	if e != nil {
		t.Fatal(e)
	}
	report := store.report(analyticsFilter{hours: 24, role: "client", pool: "daily"}, time.Now())
	m := report.Summary
	if m.Requests != 1 || m.Succeeded != 1 || m.Busy != 1 || m.Fallbacks != 1 || m.InputSamples != 1 || m.OutputSamples != 1 || m.CostSamples != 1 || m.Output != 7 || m.First50 == nil {
		t.Fatalf("incorrect live statistics: %+v", m)
	}
	recovered, _ := os.ReadFile(path)
	if !bytes.Equal(raw, recovered) {
		t.Fatal("valid history did not survive a partial append")
	}
	if rows, _ := store.batch("team", identityTag(a.ident)); len(rows) != 0 {
		t.Fatal("local-only history eligible for upload")
	}
}

func TestTeamUploadIsOptInAndRetryable(t *testing.T) {
	a := testAgent(t)
	a.cfg.ControlURL = "https://test.example"
	a.ident = Identity{URL: a.cfg.ControlURL, Token: "private"}
	a.snap.Team.ID = "team"
	record := func(role string) {
		trace := a.beginTrace("daily", role)
		trace.startAttempt(Peer{Name: "Desktop", Model: "large"})
		trace.complete(200, nil, nil)
		trace.finish()
	}
	record("")
	a.cfg.ShareAnalytics = true
	record("direct")
	record("")
	var calls int
	a.jsonClient.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		var batch struct {
			Team   string        `json:"team_id"`
			Events []metricEvent `json:"events"`
		}
		if e := json.NewDecoder(req.Body).Decode(&batch); e != nil {
			t.Fatal(e)
		}
		if batch.Team != "team" || len(batch.Events) != 1 || batch.Events[0].Role != "client" {
			t.Fatalf("wrong upload batch %+v", batch)
		}
		if calls == 1 {
			return respond(503, ""), nil
		}
		return respond(200, "{}"), nil
	})
	if err := a.syncMetrics(context.Background()); err == nil {
		t.Fatal("expected a retryable error")
	}
	if a.uploadStatus().Pending != 1 {
		t.Fatal("error advanced cursor")
	}
	a.cfg.ShareAnalytics = false
	if err := a.syncMetrics(context.Background()); err != nil || calls != 1 {
		t.Fatal("sent metrics while sharing disabled")
	}
	a.cfg.ShareAnalytics = true
	if err := a.syncMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || a.uploadStatus().Pending != 0 || a.uploadStatus().Last == nil {
		t.Fatal("acknowledgement missing")
	}
	store, err := openMetrics(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := store.batch("team", identityTag(a.ident)); len(rows) != 0 {
		t.Fatal("already acknowledged batch sent on restart")
	}
}

func TestReportPercentilesAndSamples(t *testing.T) {
	store := &metricsStore{}
	now := time.Now().UTC()
	n := int64(3)
	ttft := int64(10)
	for i := 1; i <= 20; i++ {
		event := metricEvent{Started: now.Add(-time.Duration(i) * time.Minute), Role: "client", Status: "success", Pool: "daily", Duration: int64(10 * i), Model: "qwen", Resource: "Desktop"}
		if i == 2 {
			event.TTFT = &ttft
			event.Output = &n
		}
		store.rows = append(store.rows, ledgerEntry{Event: event})
	}
	report := store.report(analyticsFilter{hours: 1, role: "client", resource: "Desktop"}, now)
	m := report.Summary
	if *m.P50 != 100 || *m.P95 != 190 || m.InputSamples != 0 || m.OutputSamples != 1 || m.UsageSamples != 1 || m.CostSamples != 0 || m.ThroughputSamples != 1 || *m.Throughput != 200 {
		t.Fatalf("invalid quantile or sample counts: %+v", m)
	}
	empty := store.report(analyticsFilter{hours: 1, role: "contributor"}, now)
	if empty.Summary.P95 != nil || empty.Summary.Throughput != nil || empty.Summary.Requests != 0 {
		t.Fatal("empty data should have unknown percentiles and throughput")
	}
}

type cancelAfterBody struct {
	io.Reader
	cancel context.CancelFunc
	tail   error
}

func (b cancelAfterBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.cancel()
		return n, b.tail
	}
	return n, err
}

type failTerminalFlush struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w failTerminalFlush) FlushError() error {
	if strings.HasSuffix(w.Body.String(), "\r\n\r\n") {
		w.cancel()
		return io.ErrClosedPipe
	}
	return nil
}

func TestCompletionDuringDisconnect(t *testing.T) {
	const done = "data: [DONE]\r\n\r\n"
	const usage = "data: {\"usage\":{\"completion_tokens\":7}}\n\n"
	const tool = "data: {\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\n"
	for _, tc := range []struct {
		name, wire, status, reason, work string
	}{
		{"done", usage + done, "success", "completed", "completed"},
		{"stop", "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n", "success", "completed", "completed"},
		{"tool", tool, "success", "completed", "completed"},
		{"clean JSON", "{\"choices\":[]}", "success", "completed", "completed"},
		{"usage alone", usage, "cancelled", "cancelled", "cancelled"},
		{"partial", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n", "cancelled", "cancelled", "cancelled"},
		{"unfinished event", "data: [DONE]\n", "cancelled", "cancelled", "cancelled"},
		{"first of two", tool, "cancelled", "cancelled", "cancelled"},
		{"failed flush", done, "cancelled", "cancelled", "cancelled"},
		{"stream error", "data: {\"error\":{\"code\":500}}\n\n" + done, "error", "upstream", "failed"},
		{"finish error", "data: {\"choices\":[{\"finish_reason\":\"error\"}]}\n\n" + done, "error", "upstream", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testAgent(t)
			setPool(a, "ordered")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				ct, tail := "text/event-stream", context.Canceled
				if tc.name == "clean JSON" {
					ct, tail = "application/json", io.EOF
				}
				// Deliver the final event in separate reads, then disconnect
				// before the provider's transport closes.
				mid := len(tc.wire) - 1
				source := io.MultiReader(strings.NewReader(tc.wire[:mid]), strings.NewReader(tc.wire[mid:]))
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(cancelAfterBody{source, cancel, tail})}, nil
			})
			body := chat
			if tc.name == "first of two" {
				body = strings.TrimSuffix(body, "}") + ",\"n\":2}"
			}
			req := httptest.NewRequest("POST", "http://127.0.0.1/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			var w http.ResponseWriter = httptest.NewRecorder()
			if tc.name == "failed flush" {
				w = failTerminalFlush{httptest.NewRecorder(), cancel}
			}
			a.localHTTP(w, req)
			if len(a.metrics.rows) != 1 || len(a.history) != 1 {
				t.Fatal("missing request history")
			}
			event := a.metrics.rows[0].Event
			if event.Status != tc.status || len(event.Attempts) != 1 || event.Attempts[0].Reason != tc.reason || a.history[0].Status != tc.work {
				t.Fatalf("event=%+v work=%s", event, a.history[0].Status)
			}
		})
	}
}
