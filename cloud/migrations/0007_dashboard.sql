CREATE TABLE dashboard_flows (
  state_hash TEXT PRIMARY KEY,
  session_hash TEXT NOT NULL,
  nonce TEXT NOT NULL,
  verifier TEXT NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX dashboard_flow_expiry ON dashboard_flows(expires);

CREATE TABLE dashboard_sessions (
  session_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  membership_version INTEGER NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX dashboard_session_expiry ON dashboard_sessions(expires);
CREATE INDEX telemetry_team_device_time ON request_events(team_id,device_id,started_ms DESC,id);
