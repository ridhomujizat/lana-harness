-- Spec 94: the project a session belongs to. '' means no project. The partial
-- index covers only sessions that have a project.
ALTER TABLE sessions ADD COLUMN project TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS sessions_project ON sessions(project) WHERE project <> '';
