-- Spec 99: durable project and standalone Workbench task orchestration.
CREATE TABLE IF NOT EXISTS orchestration_boards (
  project_id TEXT NOT NULL,
  board_id TEXT NOT NULL,
  is_default INTEGER NOT NULL DEFAULT 0,
  revision INTEGER NOT NULL DEFAULT 1,
  version INTEGER NOT NULL DEFAULT 1,
  data_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, board_id)
);
CREATE INDEX IF NOT EXISTS orchestration_boards_project ON orchestration_boards(project_id, is_default DESC);

CREATE TABLE IF NOT EXISTS orchestration_board_versions (
  project_id TEXT NOT NULL,
  board_id TEXT NOT NULL,
  version INTEGER NOT NULL,
  data_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, board_id, version)
);

CREATE TABLE IF NOT EXISTS orchestration_tasks (
  scope_key TEXT NOT NULL,
  task_id TEXT NOT NULL,
  board_id TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1,
  data_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (scope_key, task_id)
);
CREATE INDEX IF NOT EXISTS orchestration_tasks_scope_state ON orchestration_tasks(scope_key, state);
CREATE INDEX IF NOT EXISTS orchestration_tasks_active ON orchestration_tasks(state) WHERE state NOT IN ('done', 'canceled');

CREATE TABLE IF NOT EXISTS orchestration_events (
  scope_key TEXT NOT NULL,
  cursor INTEGER NOT NULL,
  event_id TEXT NOT NULL,
  task_id TEXT NOT NULL DEFAULT '',
  board_id TEXT NOT NULL DEFAULT '',
  type TEXT NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  revision INTEGER NOT NULL DEFAULT 0,
  data_json TEXT NOT NULL DEFAULT '{}',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (scope_key, cursor)
);
CREATE INDEX IF NOT EXISTS orchestration_events_id ON orchestration_events(scope_key, event_id);

CREATE TABLE IF NOT EXISTS orchestration_commands (
  scope_key TEXT NOT NULL,
  command_id TEXT NOT NULL,
  actor TEXT NOT NULL DEFAULT '',
  payload_hash TEXT NOT NULL,
  status_code INTEGER NOT NULL DEFAULT 200,
  response_json TEXT NOT NULL DEFAULT '{}',
  created_at INTEGER NOT NULL,
  PRIMARY KEY (scope_key, command_id)
);

CREATE TABLE IF NOT EXISTS orchestration_previews (
  scope_key TEXT NOT NULL,
  preview_id TEXT NOT NULL,
  data_json TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (scope_key, preview_id)
);

CREATE TABLE IF NOT EXISTS orchestration_settings (
  scope_key TEXT PRIMARY KEY,
  revision INTEGER NOT NULL DEFAULT 1,
  data_json TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS orchestration_source_associations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  scope_key TEXT NOT NULL,
  source_session_id TEXT NOT NULL,
  owner_turn_id TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL,
  workspace TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS orchestration_source_assoc_lookup ON orchestration_source_associations(scope_key, source_session_id, owner_turn_id);

CREATE TABLE IF NOT EXISTS orchestration_triggers (
  scope_key TEXT NOT NULL,
  trigger_id TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 1,
  data_json TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (scope_key, trigger_id)
);

CREATE TABLE IF NOT EXISTS orchestration_trigger_occurrences (
  occurrence_key TEXT PRIMARY KEY,
  task_id TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS orchestration_remote_receipts (
  attempt_id TEXT PRIMARY KEY,
  data_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
