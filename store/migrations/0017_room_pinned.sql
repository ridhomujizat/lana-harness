-- Spec 100 REQ-PIN-003: the time a room was pinned to the sidebar next to its
-- other per-room state. 0 means not pinned.
ALTER TABLE room_reads ADD COLUMN pinned_at INTEGER NOT NULL DEFAULT 0;
