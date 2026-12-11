CREATE TABLE teams (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL
);
CREATE TABLE users (
  id TEXT PRIMARY KEY,
  team_id TEXT NOT NULL REFERENCES teams(id),
  membership_version INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX users_team ON users(team_id);
CREATE TABLE devices (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users(id),
  name TEXT NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  last_seen INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX devices_user ON devices(user_id);
CREATE INDEX devices_seen ON devices(last_seen);
CREATE TABLE resources (
  id TEXT PRIMARY KEY,
  device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  base_url TEXT NOT NULL,
  model TEXT NOT NULL,
  kind TEXT NOT NULL
);
CREATE INDEX resources_device ON resources(device_id);
CREATE TABLE enrollments (
  secret_hash TEXT PRIMARY KEY,
  code_hash TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  name TEXT NOT NULL,
  expires INTEGER NOT NULL,
  approved_user TEXT REFERENCES users(id),
  consumed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX enroll_expiry ON enrollments(expires);
CREATE TABLE oidc_flows (
  state_hash TEXT PRIMARY KEY,
  session_hash TEXT NOT NULL,
  enrollment TEXT NOT NULL REFERENCES enrollments(secret_hash) ON DELETE CASCADE,
  nonce TEXT NOT NULL,
  verifier TEXT NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX flows_expiry ON oidc_flows(expires);
CREATE TABLE invites (
  code_hash TEXT PRIMARY KEY,
  team_id TEXT NOT NULL REFERENCES teams(id),
  issuer TEXT NOT NULL REFERENCES users(id),
  membership_version INTEGER NOT NULL,
  expires INTEGER NOT NULL
);
CREATE INDEX invite_expiry ON invites(expires);
