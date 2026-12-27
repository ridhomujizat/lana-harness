-- Spec 99 Round 2 Item H: additive short stable display key per scope on tasks (e.g. "NL-12").
ALTER TABLE orchestration_tasks ADD COLUMN task_key TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS orchestration_scope_counters (
  scope_key TEXT PRIMARY KEY,
  prefix TEXT NOT NULL,
  next_seq INTEGER NOT NULL DEFAULT 1
);

CREATE UNIQUE INDEX IF NOT EXISTS orchestration_tasks_scope_key_uniq
  ON orchestration_tasks(scope_key, task_key)
  WHERE task_key <> '';
