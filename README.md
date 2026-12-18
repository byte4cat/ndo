# ndo

A to-do list CLI shared by people and coding agents. Each git repository has its own list, and there is a personal inbox; all repositories share one SQLite database.

## Install

```sh
make install        # go install .
```

Needs Go and `git`. The database is pure-Go SQLite (no cgo).

### Shell completion

Tab completes task numbers (shown with their titles) for `show`, `update`, `edit`, `start`, `stop`, `done`, `undo` and `rm` (each offers only the tasks it applies to), branches for `branch share/drop`, and project ids for `project relink`. Completion only reads the database, never renumbers, and offers nothing before the database exists.

```sh
# zsh: put _ndo in a folder on $fpath (compinit must be loaded)
ndo completion zsh > "${fpath[1]}/_ndo"

# bash (needs the bash-completion package)
ndo completion bash > ~/.local/share/bash-completion/completions/ndo

# fish
ndo completion fish > ~/.config/fish/completions/ndo.fish
```

Run `ndo completion <shell> --help` for other ways to load it.

## Usage

```sh
ndo add write the README          # add to the current project (shared by every branch)
ndo add -b fix this branch's bug  # add to the current branch only
ndo add -i buy milk               # add to the personal inbox (the default outside a repository)
ndo add -m "- [ ] tests" ship v1  # with a description (Markdown: background, acceptance criteria, a checklist)
ndo show 3                        # the whole task, description included
ndo update 3 -t "ship v1.0"       # change the title; -m changes the description, -m "" removes it
ndo                               # = ndo list
ndo start 3                       # mark in progress; several ids may be given
ndo stop 3                        # back to pending
ndo done 3                        # complete; several ids may be given
ndo undo 3
ndo rm 3
ndo edit                          # edit the list as Markdown in $VISUAL / $EDITOR / vi
ndo edit 3                        # edit one task's title and description
```

| Command | Description |
|---|---|
| `ndo add <text...>` | The text is the task's title, one line. `-m/--description <text>` adds a description. `-b/--branch` adds to the current branch only (an error on a detached HEAD); `-i/--inbox` adds to the inbox. Outside a repository tasks always go to the inbox. |
| `ndo list` (`ls`) | Pending tasks of the current project that are shared or on the current branch; the inbox outside a repository. `-a` every branch, `-d` include completed, `-i` the inbox, `-e` every project plus the inbox. A task with a description is marked ` ≡` after its title. |
| `ndo show <id>` | Prints one task: title, id, list (project name or inbox), status, branch, creator, created and completed times, and the whole description. Numbers reach the same tasks as for `done` (`-a`, `-i`, `-e`). |
| `ndo update <id> [-t/--title <text>] [-m/--description <text>]` | Changes the title or the description of any task, whoever created it; at least one flag is required, and `-m ""` removes the description. Numbers reach the same tasks as for `done` (`-a`, `-i`, `-e`). |
| `ndo start <id...>` / `ndo stop <id...>` | `start` marks pending tasks in progress, recording who (`--actor`) and when; `stop` makes them pending again and forgets that. Starting a task in progress or stopping a pending one changes nothing; a done task is refused (`task N is done; undo it first`). Any number of tasks may be in progress. `done` completes pending and in-progress tasks alike and keeps who started it; `undo` makes a done task pending, not started. In `ndo list` tasks in progress come first, their title marked `◐ `. |
| `ndo start/stop/done/undo/remove(rm) <id...>` | If any id does not match, nothing is changed. A number only reaches the tasks `ndo list` with the same flags shows (`-a` every branch, `-e` every project and the inbox), so a number read off one list cannot change a task you cannot see; a UUID prefix reaches any task. `-i/--inbox` refuses anything outside the inbox, by number or UUID. |
| `ndo edit [id]` | Without an id, the list, with the same scope as `list` (`-a`, `-d`, `-i`). With an id, only that task (see below); numbers reach the same tasks as for `show` (`-a`, `-i`, `-e`), and `-d` is refused. |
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
- [/] in progress <!-- id:… -->
- [x] completed <!-- id:… -->
- [ ] ship v1 <!-- id:… -->
  Background and acceptance criteria.

  - [x] tests pass
  - [ ] changelog written

## branch feature-x
- [ ] only on feature-x <!-- id:… -->
```

- Delete a line to delete the task; a new line without an id adds a task; move a line to another section to change its branch; add your own `## branch <name>` section if needed. The inbox has a single `## inbox` section. `<!-- -->` comments and `# ` titles are ignored.
- The lines under a task that are indented (by two spaces) are its description, up to the next line that is not indented; blank lines between them stay part of it. A `- [ ]` there is a checklist item of the description, not a task. Write indented lines under a new task to give it a description, delete them to remove it.
- `[ ]` is pending, `[/]` in progress (as in Obsidian Tasks), `[x]` done. Changing a box starts, stops, completes or reopens the task, as `start`, `stop`, `done` and `undo` would, by you; `[x]` to `[/]` reopens and starts it.
- Only the fields you changed (text, description, status, branch) are written back: if an agent completes or starts a task while the editor is open, saving does not undo that. Tasks someone else deleted meanwhile are skipped and reported.
- If the file is malformed nothing is changed; your edits stay in the temporary file, whose path the error gives.
- `$VISUAL` / `$EDITOR` may carry arguments (e.g. `code --wait`); they are split on spaces, quoting is not supported.

### `ndo edit <id>` format

```markdown
ship v1

Background and acceptance criteria.

- [x] tests pass
- [ ] changelog written

<!-- help -->
```

- The first line is the title, one line; the description starts after a blank line. Leave the description empty to remove it. `<!-- -->` comments are ignored.
- As with the list, only what you changed (the title, the description) is written back, so an agent ticking the checklist with `ndo update` while the editor is open keeps its change unless you edited the description too. Saving the document unchanged writes nothing.
- An empty title or a title of two lines changes nothing; your edits stay in the temporary file, whose path the error gives.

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
      "description": "Markdown, or null when there is none",
      "actor": "human | agent",
      "createdAt": "2026-12-17T09:00:00Z",
      "doneAt": null,
      "startedAt": "2026-12-17T09:05:00Z, or null when not started",
      "startedBy": "human | agent, or null when not started",
      "status": "pending | in_progress | done"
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
| `add` / `show` / `update` / `edit <id>` | `{task}` (for `edit <id>` without changes, the task as it was) |
| `start` / `stop` / `done` / `undo` / `remove` / `branch share` / `branch drop` | `{tasks}` (the tasks affected) |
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
