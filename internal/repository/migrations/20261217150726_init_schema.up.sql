-- A project is one git repository. root_commit identifies it; it is NULL for a
-- project created by `ndo project split`, which is identified by the
-- checkout's local git config (ndo.project) instead.
CREATE TABLE projects (
    id          TEXT PRIMARY KEY,
    root_commit TEXT UNIQUE,
    remote_url  TEXT NOT NULL DEFAULT '',
    path        TEXT NOT NULL,
    created_at  TEXT NOT NULL
);

-- project_id NULL is the personal inbox; branch NULL is shared by every branch.
-- short_id is the human-facing number; it is unique across all tasks.
CREATE TABLE tasks (
    id         TEXT PRIMARY KEY,
    short_id   INTEGER UNIQUE,
    project_id TEXT REFERENCES projects (id),
    branch     TEXT,
    text       TEXT NOT NULL,
    actor      TEXT NOT NULL CHECK (actor IN ('human', 'agent')),
    created_at TEXT NOT NULL,
    done_at    TEXT
);

CREATE INDEX tasks_project_id_idx ON tasks (project_id, done_at);
