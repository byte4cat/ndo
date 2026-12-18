---
name: ndo
description: "Use the ndo to-do list CLI (one list per git repository, plus a personal inbox) from an agent. Use only when the user mentions ndo, or asks to record, check off or read items on their to-do list, and no mcp__todo__* tools are available. When mcp__todo__* tools exist, use them instead and do not run ndo."
---

# ndo

ndo keeps one to-do list per git repository, shared by every clone and worktree, plus a personal inbox. People and agents share the same lists, stored in one SQLite database.

## Before running ndo

- If `mcp__todo__*` tools are available (the /todo mod is on), use them and do not run `ndo` yourself.
- Check that ndo is installed: `command -v ndo || test -x ~/go/bin/ndo`. If neither exists, tell the user and stop; do not install it unless asked.
- Never run `ndo edit`, with or without a task id: it opens an editor and waits for a person. Use `ndo update` to change a title or description.

## Always

- Add `--json` to every command, and read state from the output instead of predicting it.
- Add `--actor agent` to every command that changes the list (or run with `NDO_ACTOR=agent`), so people can tell your items from theirs.
- Name tasks by their full UUID (`id` in the JSON). Never use the short numbers people see: they are renumbered whenever a person lists tasks, and `--json` output does not carry them.
- End the text of `add` with `--` first when it may start with `-`: `ndo add --json --actor agent -- "-x flag is wrong"`.
- A non-zero exit means nothing changed; the reason is on stderr as `ndo: <error>`.

## Reading the list

```bash
ndo list --json          # pending tasks of this repository: shared ones plus this branch's
ndo list --json -a       # every branch
ndo list --json -d       # include completed tasks
ndo list --json -i       # the personal inbox
```

`list --json` returns `{tasks, projects, staleBranches, scope, currentProject, currentBranch}`. Each task has `id`, `projectId` (null for the inbox), `branch` (null when shared), `text` (the title), `description` (Markdown, null when there is none), `actor` (`human` or `agent`), `createdAt`, `doneAt` (null until done), `status` (`pending`, `in_progress` or `done`), `startedAt` and `startedBy` (`human` or `agent`; null unless the task was started).

`ndo show --json <uuid>` returns `{task}`, the same task fields, for one task.

`scope` says where the tasks came from:

- `project`: a repository with an ndo project.
- `untracked`: a repository with no ndo project yet; the first `add` creates it. A repository with no commits cannot have one.
- `inbox`: the personal inbox (`-i`, or outside a repository).
- `everywhere`: every project and the inbox (`-e`).

## Changing the list

```bash
ndo add --json --actor agent -- "text"        # shared by every branch of this repository
ndo add --json --actor agent -b -- "text"     # this branch only
ndo add --json --actor agent -i -- "text"     # the personal inbox
ndo add --json --actor agent -m "description" -- "title"
ndo update --json --actor agent <uuid> -t "new title"
ndo update --json --actor agent <uuid> -m "new description"   # -m "" removes it
ndo start --json --actor agent <uuid>...      # mark in progress
ndo stop --json --actor agent <uuid>...       # back to pending
ndo done --json --actor agent <uuid>...
ndo undo --json --actor agent <uuid>...
ndo remove --json --actor agent <uuid>...
```

- Keep the title (`text`) to one short line. Put the background, the acceptance criteria and the steps in the description, the steps as a Markdown checklist (`- [ ] step`); there are no sub-tasks.
- To tick a checklist item, `show` the task, then `update -m` with the whole description, the item changed to `- [x]`. `update` replaces the description, so start from the current one.
- `update` works on any item, including items a person created.
- Add shared items on the repository's default branch, and branch-only items for work that belongs to a feature branch.
- Completing or reopening any item is fine, including items a person created.
- **Before removing an item whose `actor` is `human`, ask the user and wait for a yes.** Remove your own items freely. Prefer `done` over `remove` for finished work.
- `start` refuses a done task (`undo` it first). `undo` makes a task pending, not started.
- `start`, `stop`, `done`, `undo` and `remove` accept several UUIDs; if any does not match, nothing changes. Add `-i` to refuse anything outside the inbox.

## Working with the list

- Read the list before starting new work.
- Everything the user asks you to do goes on the list before you do it: `add` it, `start` it, then work on it. That includes small requests made along the way and things asked "while you're at it".
- Only replies that are purely information need no item: answering a question, explaining, reading files or looking things up, without acting. Anything that makes something happen, here or on a remote machine, needs one: editing files, starting or restarting a service, deploying, sending a message, git operations, running a command that changes state. When unsure, add it.
- Things you notice along the way but will not do now also go on the list, so they are not forgotten.
- `start` each item when you begin it. Several items may be in progress at once, for example work done in parallel or handed to a subagent. As soon as an item is no longer being worked on, `done` it if it is finished or `stop` it if it is not; never leave it in progress.
- Do not `stop` an item someone else started (a person, or another agent session: see `startedBy` and whether you started it) unless the user asks.
- Do not touch branches' tasks with `ndo branch share` / `ndo branch drop`, or projects with `ndo project split` / `relink`, unless the user asks.
