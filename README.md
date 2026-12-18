# ndo

A to-do list CLI shared by people and coding agents. Each git repository has its own list, and there is a personal inbox; all repositories share one SQLite database.

## Install

```sh
make install        # go install .
```

Needs Go and `git`. The database is pure-Go SQLite (no cgo).

## Usage

```sh
ndo add write the README          # add to the current project (shared by every branch)
ndo add -b fix this branch's bug  # add to the current branch only
ndo add -i buy milk               # add to the personal inbox (the default outside a repository)
ndo                               # = ndo list
ndo done 3                        # complete; several ids may be given
ndo undo 3
ndo rm 3
ndo edit                          # edit as Markdown in $VISUAL / $EDITOR / vi
```

| Command | Description |
|---|---|
| `ndo add <text...>` | `-b/--branch` adds to the current branch only (an error on a detached HEAD); `-i/--inbox` adds to the inbox. Outside a repository tasks always go to the inbox. |
| `ndo list` (`ls`) | Pending tasks of the current project that are shared or on the current branch; the inbox outside a repository. `-a` every branch, `-d` include completed, `-i` the inbox, `-e` every project plus the inbox. |
| `ndo done/undo/remove(rm) <id...>` | If any id does not match, nothing is changed. A number only reaches the tasks `ndo list` with the same flags shows (`-a` every branch, `-e` every project and the inbox), so a number read off one list cannot change a task you cannot see; a UUID prefix reaches any task. `-i/--inbox` refuses anything outside the inbox, by number or UUID. |
| `ndo edit` | Same scope as `list` (`-a`, `-d`, `-i`). |
| `ndo projects` | Every project (short id, name, pending count, remote, path) and the inbox's pending count. |
| `ndo project split` | A fork shares its root commit with upstream; run this in the fork's checkout to make it a new, empty project. |
| `ndo project relink <project-id-prefix>` | After rewritten history changed the root commit, link an existing project to the current checkout. |
| `ndo branch share <branch>` | Make the branch's tasks shared. |
| `ndo branch drop <branch>` | Delete the branch's tasks (completed ones too). |
| `ndo backup <file>` | Write a consistent copy of the database; refuses an existing file. |

Global flags: `--json` (for programs) and `--actor human|agent`. `ndo --skill` prints a skill file that teaches coding agents to use ndo; install it with `ndo --skill > ~/.claude/skills/ndo/SKILL.md` (Claude Code), and run it again after upgrading ndo. Errors go to stderr as `ndo: <error>` with exit code 1.

### Task ids

- Pending tasks have a short number, from **one numbering shared by every project and the inbox**.
- When a person lists tasks (text output), pending tasks are renumbered from 1 by creation time; the numbers then stay until the next listing. A task just completed keeps its number until the next listing, so `ndo undo 3` right after `ndo done 3` works. New tasks take the next number.
- `--json` listings **never renumber**. Programs always use the UUID.
- Arguments are a number or a UUID prefix (at least 4 characters, case-insensitive). A number is tried as a task number first, then, if it has at least 4 digits, as a UUID prefix.
- Ids are random (version 4) UUIDs, so short prefixes are usually unique.

### `ndo edit` format

```markdown
# ndo: myproject

## shared
- [ ] pending <!-- id:… -->
- [x] completed <!-- id:… -->

## branch feature-x
- [ ] only on feature-x <!-- id:… -->
```

- Delete a line to delete the task; a new line without an id adds a task; move a line to another section to change its branch; add your own `## branch <name>` section if needed. The inbox has a single `## inbox` section. `<!-- -->` comments and `# ` titles are ignored.
- Only the fields you changed (text, done, branch) are written back: if an agent completes a task while the editor is open, saving does not make it pending again. Tasks someone else deleted meanwhile are skipped and reported.
- If the file is malformed nothing is changed; your edits stay in the temporary file, whose path the error gives.
- `$VISUAL` / `$EDITOR` may carry arguments (e.g. `code --wait`); they are split on spaces, quoting is not supported.

## How projects are identified

- One git repository is one project, identified by the **root commit** reachable from HEAD (the smallest one if there are several), so every clone and every worktree of a repository is the same project.
- A project is created when the first task is added in the repository; listing does not create it. A repository without commits cannot have project tasks, but `-i` still adds to the inbox.
- ndo also records the origin URL (without user name, password or token) and the main checkout where the project was last seen; the project name is that folder's name.
- `split`, and `relink` in some cases, write `ndo.project=<project UUID>` to the repository's local git config (shared by all worktrees).
  - **Limitation**: this setting does not travel with clones. A fork cloned again elsewhere, or on another computer, first maps to the upstream project; run `ndo project relink <fork's project id>` (or `split`) again.
- `relink` merges only after rewritten history: when the target project is identified by root commit and the checkout maps to another (automatically created) project by its root commit, that project's tasks move to the target and it is deleted, and the target takes the new root commit. Otherwise (the target is a split project, or the checkout is already linked through git config) only the git config link is written and no tasks move.

## Data location

- Database: `$NDO_DB`, else `$XDG_DATA_HOME/ndo/ndo.db` (a relative `XDG_DATA_HOME` is ignored), else `~/.local/share/ndo/ndo.db`.
- Moving to another computer: `ndo backup ndo-backup.db`, then copy the file to the database location on the new computer. The database runs in WAL mode, so copying `ndo.db` directly can miss data still in the WAL.
- Several processes (agent sessions, worktrees, people) may use ndo at once: every write runs in a `BEGIN IMMEDIATE` transaction, and creating or migrating the database is serialised with a lock file (`ndo.db.lock`).

## Environment variables

| Variable | Purpose |
|---|---|
| `NDO_DB` | Database path |
| `NDO_ACTOR` | Default creator (`human` / `agent`); `--actor` wins |
| `VISUAL`, `EDITOR` | Editor for `ndo edit`; `vi` by default |

## JSON output (a contract)

Fields are only ever added, never renamed or removed. Times are RFC 3339 in UTC.

```json
{
  "tasks": [
    {
      "id": "…uuid…",
      "projectId": "…uuid…, or null for the inbox",
      "branch": "feature-x, or null when shared",
      "text": "…",
      "actor": "human | agent",
      "createdAt": "2026-12-17T09:00:00Z",
      "doneAt": null
    }
  ],
  "projects": [{ "id": "…", "name": "…", "rootCommit": "… or null", "remoteUrl": "… or null", "path": "…" }],
  "staleBranches": [],
  "scope": "project",
  "currentProject": { "id": "…", "name": "…", "rootCommit": "…", "remoteUrl": "…", "path": "…" },
  "currentBranch": "main"
}
```

`scope` in `list` says where the tasks come from:

- `project`: inside a repository that has an ndo project. `currentProject` is that project; `currentBranch` is the checked-out branch, or null on a detached HEAD.
- `untracked`: inside a repository that has no ndo project yet (nothing added, or no commits). `currentProject` is null; `currentBranch` is set as for `project`.
- `inbox`: the personal inbox, with `-i` or outside a repository. `currentProject` and `currentBranch` are null.
- `everywhere`: every project and the inbox, with `-e`. `currentProject` and `currentBranch` are null.

| Command | Output |
|---|---|
| `list` | `{tasks, projects, staleBranches, scope, currentProject, currentBranch}` |
| `add` | `{task}` |
| `done` / `undo` / `remove` / `branch share` / `branch drop` | `{tasks}` (the tasks affected) |
| `edit` | `{added, updated, removed, skipped}` |
| `projects` | `{projects: [... + pendingCount], inboxPendingCount}` |
| `project relink` | `{project, mergedProject, movedTasks, linkedByConfig}` |
| `project split` | `{project}` |
| `backup` | `{path}` |

`--json` carries no task numbers. When the current project has pending tasks on branches that no longer exist, `staleBranches` lists them and stderr suggests `ndo branch share` / `ndo branch drop`.

## Development

```sh
make check                       # gofmt -s, go vet, golangci-lint, go test -race
make build                       # builds ./ndo
make migration name=<description> # creates a new migration with golang-migrate
```

- Layers: `cmd/` (cobra commands) → `internal/usecase` → `internal/repository` (SQLite) / `internal/gitrepo` (git) / `internal/editor` → `internal/domain`. `main.go` wires them and hands `cmd` an `Open` function, so the database is only opened when a command needs it.
- Migrations live in `internal/repository/migrations/` and are embedded in the binary; applied ones are never changed, add a new one instead.
- Tests run the real `git`, isolated from your settings with a temporary `GIT_CONFIG_GLOBAL`.
