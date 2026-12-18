package cmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/cmd"
	"github.com/byte4cat/ndo/internal/config"
	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/repository"
	"github.com/byte4cat/ndo/internal/testutil"
)

// subprocessEnv makes the test binary act as the ndo command, so tests can
// run several real ndo processes at once.
const subprocessEnv = "NDO_TEST_AS_CLI"

func TestMain(m *testing.M) {
	if os.Getenv(subprocessEnv) == "1" {
		os.Exit(runAsCLI())
	}
	cleanup, err := testutil.IsolateGit()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// runAsCLI runs ndo with the arguments after "--", wired like main.
func runAsCLI() int {
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	return cmd.Run(context.Background(), args, cmd.Deps{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Getenv: os.Getenv, Getwd: os.Getwd, Now: time.Now,
		Open: openWith(&testutil.FakeEditor{}),
	})
}

// openWith wires the services like main does, with a fake editor.
func openWith(editor domain.Editor) func(context.Context, config.Config) (cmd.Services, error) {
	return func(ctx context.Context, cfg config.Config) (cmd.Services, error) {
		store, err := repository.Open(ctx, cfg.DBPath)
		if err != nil {
			return cmd.Services{}, err
		}
		s := testutil.Wire(store, editor, os.TempDir())
		return cmd.Services{
			Tasks: s.Tasks, Projects: s.Projects, Edit: s.Edit, Backup: s.Backup, Close: store.Close,
		}, nil
	}
}

type harness struct {
	env    map[string]string
	dir    string
	clock  *testutil.Clock
	editor *testutil.FakeEditor
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return &harness{
		env:    map[string]string{"NDO_DB": testutil.DBPath(t), "HOME": t.TempDir()},
		dir:    t.TempDir(),
		clock:  testutil.NewClock(),
		editor: &testutil.FakeEditor{},
	}
}

type runResult struct {
	code   int
	stdout string
	stderr string
}

func (h *harness) run(args ...string) runResult {
	var stdout, stderr bytes.Buffer
	code := cmd.Run(context.Background(), args, cmd.Deps{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(k string) string { return h.env[k] },
		Getwd:  func() (string, error) { return h.dir, nil },
		Now:    h.clock.Now,
		Open:   openWith(h.editor),
	})
	return runResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestRun_HelpCreatesNothing(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{{"--help"}, {"add", "--help"}, {"completion", "bash"}} {
		r := h.run(args...)
		assert.Equal(t, 0, r.code, args)
	}
	_, err := os.Stat(filepath.Dir(h.env["NDO_DB"]))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestRun_SkillPrintsTheSkillFileAndOpensNothing(t *testing.T) {
	h := newHarness(t)
	r := h.run("--skill")
	require.Equal(t, 0, r.code, r.stderr)
	assert.True(t, strings.HasPrefix(r.stdout, "---\nname: ndo\n"), r.stdout)
	assert.Contains(t, r.stdout, "--actor agent")
	assert.Empty(t, r.stderr)
	_, err := os.Stat(filepath.Dir(h.env["NDO_DB"]))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestRun_Errors(t *testing.T) {
	testCases := []struct {
		Name   string
		Args   []string
		Env    map[string]string
		Stderr string
	}{
		{Name: "unknown task", Args: []string{"done", "42"}, Stderr: "ndo: no such task: no task numbered 42"},
		{Name: "--inbox with --branch", Args: []string{"add", "-i", "-b", "x"}, Stderr: "ndo: if any flags in the group [branch inbox] are set none of the others can be"},
		{Name: "--branch outside a repo", Args: []string{"add", "-b", "x"}, Stderr: "not inside a git repository"},
		{Name: "bad actor", Args: []string{"add", "--actor", "bot", "x"}, Stderr: `ndo: --actor: invalid input: unknown actor "bot"`},
		{Name: "bad NDO_ACTOR", Args: []string{"list"}, Env: map[string]string{"NDO_ACTOR": "robot"}, Stderr: "ndo: NDO_ACTOR:"},
		{Name: "unknown command", Args: []string{"frobnicate"}, Stderr: "ndo: unknown command"},
		{Name: "missing text", Args: []string{"add"}, Stderr: "ndo: requires at least 1 arg"},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			h := newHarness(t)
			for k, v := range tc.Env {
				h.env[k] = v
			}
			r := h.run(tc.Args...)
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.stderr, tc.Stderr)
			assert.Empty(t, r.stdout)
		})
	}
}

func TestRun_TaskFlow(t *testing.T) {
	h := newHarness(t)
	h.dir = testutil.NewRepoWithCommit(t, "proj")

	r := h.run("add", "write", "the", "docs")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "added 1: write the docs\n", r.stdout)

	r = h.run("add", "--actor", "agent", "-b", "fix", "bug")
	require.Equal(t, 0, r.code, r.stderr)

	t.Run("bare ndo lists with branch and agent marks", func(t *testing.T) {
		r := h.run()
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "proj\n  1  write the docs\n  2  fix bug  @main (agent)\n", r.stdout)
	})

	t.Run("done then undo by number", func(t *testing.T) {
		r := h.run("done", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "completed 1: write the docs\n", r.stdout)
		r = h.run("undo", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "reopened 1: write the docs\n", r.stdout)
	})

	t.Run("ls -d shows completed tasks", func(t *testing.T) {
		require.Equal(t, 0, h.run("done", "2").code)
		r := h.run("ls", "-d")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Contains(t, r.stdout, "✓  fix bug")
	})

	t.Run("rm", func(t *testing.T) {
		r := h.run("rm", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "removed 1: write the docs\n", r.stdout)
		r = h.run("list")
		assert.Equal(t, "proj\n  no tasks\n", r.stdout)
	})
}

func TestRun_InboxGuardOnTaskCommands(t *testing.T) {
	h := newHarness(t)
	h.dir = testutil.NewRepoWithCommit(t, "proj")
	require.Equal(t, 0, h.run("add", "-i", "in the inbox").code)
	require.Equal(t, 0, h.run("add", "in the project").code)

	testCases := []struct {
		Name string
		Args []string
	}{
		{Name: "done", Args: []string{"done", "-i", "2"}},
		{Name: "undo", Args: []string{"undo", "-i", "2"}},
		{Name: "rm", Args: []string{"rm", "-i", "2"}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s refuses a project task", i+1, tc.Name), func(t *testing.T) {
			r := h.run(tc.Args...)
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.stderr, "ndo: no such task: task 2 is not in the inbox")
			assert.Empty(t, r.stdout)
		})
	}
	require.Equal(t, 0, h.run("list").code)
	assert.Equal(t, "proj\n  2  in the project\n", h.run("list").stdout, "the refused calls changed nothing")

	t.Run("done, undo and rm accept an inbox task", func(t *testing.T) {
		r := h.run("done", "-i", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "completed 1: in the inbox\n", r.stdout)
		r = h.run("undo", "--inbox", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "reopened 1: in the inbox\n", r.stdout)
		r = h.run("rm", "-i", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "removed 1: in the inbox\n", r.stdout)
	})

	t.Run("without -i a number reaches any list", func(t *testing.T) {
		r := h.run("done", "2")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "completed 2: in the project\n", r.stdout)
	})
}

// A number only reaches what `ndo list` with the same flags shows: on main,
// `ndo done 1` once completed a feature-only task the list did not show.
func TestRun_NumbersReachOnlyTheListedTasks(t *testing.T) {
	h := newHarness(t)
	h.dir = testutil.NewRepoWithCommit(t, "proj")
	testutil.Git(t, h.dir, "checkout", "-q", "-b", "feature")
	require.Equal(t, 0, h.run("add", "-b", "feature only").code)
	testutil.Git(t, h.dir, "checkout", "-q", "main")
	require.Equal(t, 0, h.run("add", "shared").code)
	require.Equal(t, 0, h.run("add", "-i", "in the inbox").code)
	r := h.run("list")
	require.Equal(t, "proj\n  2  shared\n", r.stdout, "numbering is global, so the hidden feature task holds 1")

	testCases := []struct {
		Name string
		Args []string
	}{
		{Name: "a task on another branch", Args: []string{"done", "1"}},
		{Name: "an inbox task from inside a repository", Args: []string{"rm", "3"}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s is refused", i+1, tc.Name), func(t *testing.T) {
			r := h.run(tc.Args...)
			assert.Equal(t, 1, r.code)
			assert.Contains(t, r.stderr, "is not in this list; add -a for every branch, -i for the inbox or -e for everywhere")
			assert.Empty(t, r.stdout)
		})
	}

	t.Run("the flags that show a task let its number reach it", func(t *testing.T) {
		r := h.run("done", "-a", "1")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "completed 1: feature only\n", r.stdout)
		r = h.run("undo", "-e", "1")
		require.Equal(t, 0, r.code, r.stderr)
		r = h.run("rm", "-i", "3")
		require.Equal(t, 0, r.code, r.stderr)
		assert.Equal(t, "removed 3: in the inbox\n", r.stdout)
	})

	t.Run("a UUID prefix reaches any task", func(t *testing.T) {
		out := h.run("list", "--json", "-a").stdout
		var listed struct {
			Tasks []struct {
				ID     string  `json:"id"`
				Branch *string `json:"branch"`
			} `json:"tasks"`
		}
		require.NoError(t, json.Unmarshal([]byte(out), &listed))
		var featureID string
		for _, task := range listed.Tasks {
			if task.Branch != nil {
				featureID = task.ID
			}
		}
		require.NotEmpty(t, featureID)
		r := h.run("done", featureID[:8])
		require.Equal(t, 0, r.code, r.stderr)
	})
}

func TestRun_JSON(t *testing.T) {
	h := newHarness(t)
	h.dir = testutil.NewRepoWithCommit(t, "proj")

	r := h.run("--json", "add", "-b", "task")
	require.Equal(t, 0, r.code, r.stderr)
	var added struct {
		Task map[string]any `json:"task"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &added))
	assert.ElementsMatch(t,
		[]string{"id", "projectId", "branch", "text", "actor", "createdAt", "doneAt"},
		keys(added.Task), "the JSON task fields are a contract")
	assert.Equal(t, "main", added.Task["branch"])
	assert.Equal(t, "human", added.Task["actor"])
	assert.Nil(t, added.Task["doneAt"])

	t.Run("list", func(t *testing.T) {
		r := h.run("list", "--json")
		require.Equal(t, 0, r.code, r.stderr)
		var list struct {
			Tasks         []map[string]any `json:"tasks"`
			Projects      []map[string]any `json:"projects"`
			StaleBranches []string         `json:"staleBranches"`
		}
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &list))
		require.Len(t, list.Tasks, 1)
		assert.Equal(t, added.Task["id"], list.Tasks[0]["id"])
		require.Len(t, list.Projects, 1)
		assert.Equal(t, "proj", list.Projects[0]["name"])
		assert.NotNil(t, list.StaleBranches)
	})

	t.Run("empty inbox lists as empty arrays", func(t *testing.T) {
		r := h.run("--json", "list", "-i")
		require.Equal(t, 0, r.code, r.stderr)
		assert.JSONEq(t,
			`{"tasks":[],"projects":[],"staleBranches":[],"scope":"inbox","currentProject":null,"currentBranch":null}`,
			r.stdout)
	})

	t.Run("done by uuid prefix", func(t *testing.T) {
		id := added.Task["id"].(string)
		r := h.run("--json", "done", strings.ToUpper(id[:8]))
		require.Equal(t, 0, r.code, r.stderr)
		assert.Contains(t, r.stdout, `"doneAt": "2026-12-17T09:00:01Z"`)
	})

	t.Run("projects", func(t *testing.T) {
		r := h.run("projects", "--json")
		require.Equal(t, 0, r.code, r.stderr)
		var v struct {
			Projects []map[string]any `json:"projects"`
			Inbox    *int             `json:"inboxPendingCount"`
		}
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &v))
		require.Len(t, v.Projects, 1)
		assert.InDelta(t, 0, v.Projects[0]["pendingCount"], 0)
		require.NotNil(t, v.Inbox)
	})
}

func TestRun_JSONListScope(t *testing.T) {
	repo := testutil.NewRepoWithCommit(t, "proj")
	untracked := testutil.NewRepoWithCommit(t, "untracked")
	fresh := testutil.NewRepo(t, "fresh")
	detached := testutil.NewRepoWithCommit(t, "detached")
	testutil.Git(t, detached, "checkout", "-q", "--detach")

	h := newHarness(t)
	h.dir = repo
	require.Equal(t, 0, h.run("add", "x").code)
	h.dir = detached
	require.Equal(t, 0, h.run("add", "y").code)

	testCases := []struct {
		Name    string
		Dir     string
		Args    []string
		Scope   string
		Project string // name of currentProject; "" for null
		Branch  string // "" for null
	}{
		{Name: "repo with a project", Dir: repo, Scope: "project", Project: "proj", Branch: "main"},
		{Name: "repo without a project", Dir: untracked, Scope: "untracked", Branch: "main"},
		{Name: "repo without commits", Dir: fresh, Scope: "untracked", Branch: "main"},
		{Name: "detached HEAD", Dir: detached, Scope: "project", Project: "detached"},
		{Name: "outside a repo", Dir: t.TempDir(), Scope: "inbox"},
		{Name: "--inbox in a repo", Dir: repo, Args: []string{"-i"}, Scope: "inbox"},
		{Name: "--everywhere", Dir: repo, Args: []string{"-e"}, Scope: "everywhere"},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			h.dir = tc.Dir
			r := h.run(append([]string{"list", "--json"}, tc.Args...)...)
			require.Equal(t, 0, r.code, r.stderr)
			var v struct {
				Scope          string          `json:"scope"`
				CurrentProject *map[string]any `json:"currentProject"`
				CurrentBranch  *string         `json:"currentBranch"`
			}
			require.NoError(t, json.Unmarshal([]byte(r.stdout), &v))
			assert.Equal(t, tc.Scope, v.Scope)
			if tc.Project == "" {
				assert.Nil(t, v.CurrentProject)
			} else if assert.NotNil(t, v.CurrentProject) {
				assert.Equal(t, tc.Project, (*v.CurrentProject)["name"])
			}
			if tc.Branch == "" {
				assert.Nil(t, v.CurrentBranch)
			} else if assert.NotNil(t, v.CurrentBranch) {
				assert.Equal(t, tc.Branch, *v.CurrentBranch)
			}
		})
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRun_JSONListDoesNotRenumber(t *testing.T) {
	h := newHarness(t)
	for _, text := range []string{"a", "b", "c"} {
		require.Equal(t, 0, h.run("add", text).code)
	}
	require.Equal(t, 0, h.run("rm", "1").code)

	require.Equal(t, 0, h.run("--json").code)
	r := h.run("done", "3")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "completed 3: c\n", r.stdout, "numbers stay put across JSON listings")

	r = h.run("list")
	assert.Equal(t, "inbox\n  1  b\n", r.stdout, "a person's listing renumbers")
}

func TestRun_StaleBranchHint(t *testing.T) {
	h := newHarness(t)
	h.dir = testutil.NewRepoWithCommit(t, "proj")
	testutil.Git(t, h.dir, "checkout", "-q", "-b", "old")
	require.Equal(t, 0, h.run("add", "-b", "leftover").code)
	testutil.Git(t, h.dir, "checkout", "-q", "main")
	testutil.Git(t, h.dir, "branch", "-q", "-D", "old")

	r := h.run()
	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stderr, "ndo branch share old")
	assert.Contains(t, r.stderr, "ndo branch drop old")
	assert.NotContains(t, r.stdout, "leftover")

	r = h.run("branch", "share", "old")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "shared 1 task(s) of branch old\n", r.stdout)
	r = h.run()
	assert.Empty(t, r.stderr)
	assert.Contains(t, r.stdout, "leftover")
}

func TestRun_Edit(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("add", "edit me").code)

	h.editor.Fn = func(doc string) string { return doc }
	r := h.run("edit")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "no changes\n", r.stdout)

	h.editor.Fn = func(doc string) string { return strings.Replace(doc, "- [ ] edit me", "- [x] edited", 1) }
	r = h.run("edit")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "added 0, updated 1, removed 0\n", r.stdout)

	h.editor.Fn = func(doc string) string { return doc + "garbage\n" }
	r = h.run("edit")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.stderr, "nothing was changed, your edits are kept in ")
	kept := strings.TrimSpace(r.stderr[strings.LastIndex(r.stderr, " ")+1:])
	t.Cleanup(func() { _ = os.Remove(kept) })
	content, err := os.ReadFile(kept)
	require.NoError(t, err)
	assert.Contains(t, string(content), "garbage")
}

func TestRun_Backup(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, 0, h.run("add", "x").code)

	r := h.run("backup", "copy.db")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "backed up to "+filepath.Join(h.dir, "copy.db")+"\n", r.stdout)

	r = h.run("backup", "copy.db")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.stderr, "already exists")
}

// TestRun_ConcurrentProcesses starts several real ndo processes on a
// database that does not exist yet, all adding to the same repository.
func TestRun_ConcurrentProcesses(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	dbPath := testutil.DBPath(t)
	repo := testutil.NewRepoWithCommit(t, "proj")
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)

	const processes = 8
	var wg sync.WaitGroup
	outputs := make([]string, processes)
	errs := make([]error, processes)
	for i := range processes {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			dir := repo
			if i%2 == 1 {
				dir = wt
			}
			c := exec.CommandContext(ctx, exe, "-test.run=^$", "--", "add", "--actor", "agent", fmt.Sprintf("task %d", i))
			c.Dir = dir
			c.Env = append(os.Environ(), subprocessEnv+"=1", "NDO_DB="+dbPath)
			out, err := c.CombinedOutput()
			outputs[i], errs[i] = string(out), err
		})
	}
	wg.Wait()
	for i := range processes {
		require.NoError(t, errs[i], "process %d: %s", i, outputs[i])
	}

	h := newHarness(t)
	h.env["NDO_DB"] = dbPath
	h.dir = repo
	r := h.run("--json", "list", "-a")
	require.Equal(t, 0, r.code, r.stderr)
	var list struct {
		Tasks []struct {
			ID        string `json:"id"`
			ProjectID string `json:"projectId"`
		} `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &list))
	require.Len(t, list.Tasks, processes)
	for _, task := range list.Tasks {
		assert.Equal(t, list.Tasks[0].ProjectID, task.ProjectID, "one repository is one project")
	}

	numbers := map[string]bool{}
	for _, out := range outputs {
		number, _, _ := strings.Cut(strings.TrimPrefix(out, "added "), ":")
		assert.False(t, numbers[number], "number %s handed out twice", number)
		numbers[number] = true
	}
	assert.Len(t, numbers, processes)
}
