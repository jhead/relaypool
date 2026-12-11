CREATE TABLE request_events (
  team_id TEXT NOT NULL REFERENCES teams(id),
  device_id TEXT NOT NULL,
  id TEXT NOT NULL,
  started_ms INTEGER NOT NULL,
  pool TEXT NOT NULL,
  model TEXT NOT NULL,
  resource TEXT NOT NULL,
  status TEXT NOT NULL CHECK(status IN ('success','error','cancelled')),
  http_status INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL,
  ttft_ms INTEGER,
  input_tokens INTEGER,
  output_tokens INTEGER,
  cost_usd REAL,
  fallback INTEGER NOT NULL,
  busy_skips INTEGER NOT NULL,
  attempts TEXT NOT NULL,
  PRIMARY KEY (team_id,device_id,id)
);
CREATE INDEX telemetry_team_time ON request_events(team_id,started_ms DESC,device_id,id);
CREATE INDEX telemetry_expiry ON request_events(started_ms);
CREATE INDEX telemetry_team_pool ON request_events(team_id,pool,started_ms DESC);
CREATE INDEX telemetry_team_model ON request_events(team_id,model,started_ms DESC);
CREATE INDEX telemetry_team_resource ON request_events(team_id,resource,started_ms DESC);
