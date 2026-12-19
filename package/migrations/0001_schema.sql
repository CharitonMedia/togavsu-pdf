-- PDF module schema (mod_pdf). Every row is the module's working state: no firm record
-- lives here. Core records are linked by id only (users, matters, files, versions), so a
-- working copy never holds back a core purge.

-- A working copy of a PDF in the work folder (docs/<id>/). origin is where it came
-- from: a core file version, a local upload, or the output of an operation.
CREATE TABLE workspace_documents (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  matter_id TEXT NULL,
  file_id TEXT NULL,
  version_id TEXT NULL,
  name TEXT NOT NULL,
  size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
  sha256 TEXT NOT NULL,
  attorney_only BOOLEAN NOT NULL DEFAULT false,
  dirty BOOLEAN NOT NULL DEFAULT false,
  origin TEXT NOT NULL CHECK (origin IN ('file', 'upload', 'output')),
  job_id TEXT NULL,
  created_at TIMESTAMPTZ NOT NULL,
  last_used_at TIMESTAMPTZ NOT NULL,
  CHECK (origin <> 'file' OR file_id IS NOT NULL)
);

CREATE INDEX workspace_documents_user_idx ON workspace_documents (user_id, last_used_at DESC);
CREATE INDEX workspace_documents_used_idx ON workspace_documents (last_used_at);

-- A chunked local upload in progress (tmp/<id>.part).
CREATE TABLE uploads (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  name TEXT NOT NULL,
  size_bytes BIGINT NOT NULL CHECK (size_bytes > 0),
  received_bytes BIGINT NOT NULL DEFAULT 0 CHECK (received_bytes >= 0),
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX uploads_updated_idx ON uploads (updated_at);

-- A job: an operation, a tool or a host command that runs in the queue. Its arguments
-- are never stored (a protect password travels in them).
CREATE TABLE jobs (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL,
  matter_id TEXT NULL,
  kind TEXT NOT NULL CHECK (kind IN ('host', 'op', 'tool')),
  name TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
  progress JSONB NULL,
  result JSONB NULL,
  error JSONB NULL,
  created_at TIMESTAMPTZ NOT NULL,
  started_at TIMESTAMPTZ NULL,
  finished_at TIMESTAMPTZ NULL
);

CREATE INDEX jobs_user_idx ON jobs (user_id, created_at DESC);
CREATE INDEX jobs_finished_idx ON jobs (finished_at) WHERE finished_at IS NOT NULL;

-- One person's RaioPDF preference values (the UI's storage keys).
CREATE TABLE prefs (
  user_id TEXT NOT NULL,
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (user_id, key)
);

-- Firm defaults an admin published for the keys that allow sharing. Saved signatures
-- never land here.
CREATE TABLE firm_prefs (
  key TEXT PRIMARY KEY CHECK (key <> 'raiopdf.saved-signatures'),
  value TEXT NOT NULL,
  set_by TEXT NOT NULL,
  set_at TIMESTAMPTZ NOT NULL
);

-- A firm's value for one place in a court pack (a JSON pointer into the pack). seq is the
-- order the values were set in, which is the order @raiopdf/rules merges them.
CREATE TABLE pack_overrides (
  pack_id TEXT NOT NULL,
  pointer TEXT NOT NULL CHECK (pointer LIKE '/%'),
  value JSONB NOT NULL,
  changed_by TEXT NOT NULL,
  changed_at TIMESTAMPTZ NOT NULL,
  seq BIGINT NOT NULL,
  PRIMARY KEY (pack_id, pointer)
);

-- A firm pack: a copy of a bundled or firm pack, renamed, for a court no bundled pack
-- covers.
CREATE TABLE firm_packs (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  source_pack_id TEXT NOT NULL,
  pack JSONB NOT NULL,
  created_by TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL
);
