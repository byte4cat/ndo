-- A task is in progress while started_at is set and done_at is not.
-- started_by is who started it.
ALTER TABLE tasks ADD COLUMN started_at TEXT;
ALTER TABLE tasks ADD COLUMN started_by TEXT CHECK (started_by IN ('human', 'agent'));
