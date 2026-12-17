// Package testutil holds helpers shared by ndo's tests.
package testutil

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/gitrepo"
	"github.com/byte4cat/ndo/internal/repository"
	"github.com/byte4cat/ndo/internal/usecase"
)

// gitConfig keeps tests away from the user's git settings (signing, hooks)
// and makes the default branch predictable.
const gitConfig = `[user]
	name = ndo test
	email = test@example.com
[commit]
	gpgsign = false
[tag]
	gpgsign = false
[init]
	defaultBranch = main
[core]
	hooksPath = /dev/null
`

// IsolateGit points git at a throwaway global config for the whole test
// binary. Call it from TestMain before m.Run; the returned function cleans up.
func IsolateGit() (func(), error) {
	dir, err := os.MkdirTemp("", "ndo-test-git-")
	if err != nil {
		return nil, fmt.Errorf("create git config folder: %w", err)
	}
	path := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(path, []byte(gitConfig), 0o600); err != nil {
		return nil, fmt.Errorf("write git config: %w", err)
	}
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL":   path,
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(key, value); err != nil {
			return nil, fmt.Errorf("set %s: %w", key, err)
		}
	}
	return func() {
		// Best effort: a leftover temp folder does not affect results.
		_ = os.RemoveAll(dir)
	}, nil
}

// Git runs git in dir and returns its trimmed output.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// NewRepo creates an empty repository named name in a temporary folder.
func NewRepo(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	Git(t, dir, "init", "-q")
	return dir
}

// NewRepoWithCommit creates a repository with one commit on main.
func NewRepoWithCommit(t *testing.T, name string) string {
	t.Helper()
	dir := NewRepo(t, name)
	// The name is in the message: identical empty commits made in the same
	// second would otherwise share a hash, making two repos one project.
	Commit(t, dir, "initial commit of "+name)
	return dir
}

// Commit makes an empty commit.
func Commit(t *testing.T, dir, message string) {
	t.Helper()
	Git(t, dir, "commit", "-q", "--allow-empty", "-m", message)
}

// DBPath returns a database path in a fresh temporary folder.
func DBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "data", "ndo.db")
}

// OpenStore opens a store at path and closes it when the test ends.
func OpenStore(t *testing.T, path string) *repository.Store {
	t.Helper()
	store, err := repository.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

// Clock returns fixed, strictly increasing times, so tests do not depend on
// the system clock or on two calls landing in the same instant.
type Clock struct {
	next time.Time
}

// NewClock returns a Clock starting at a fixed time.
func NewClock() *Clock {
	return &Clock{next: time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)}
}

// Now returns the next time, one second after the previous one.
func (c *Clock) Now() time.Time {
	now := c.next
	c.next = c.next.Add(time.Second)
	return now
}

// Services are the use cases wired to a real database and git, as main
// wires them.
type Services struct {
	Store    *repository.Store
	Tasks    *usecase.TaskUsecase
	Projects *usecase.ProjectUsecase
	Edit     *usecase.EditUsecase
	Backup   *usecase.BackupUsecase
	TaskRepo domain.TaskRepository
}

// NewServices opens the database at dbPath and wires the use cases; edit
// documents go to a temporary folder and are edited by editor.
func NewServices(t *testing.T, dbPath string, editor domain.Editor) *Services {
	t.Helper()
	s := Wire(OpenStore(t, dbPath), editor, t.TempDir())
	return &s
}

// Wire builds the use cases on an open store, with real git and the given
// editor writing its documents to tempDir.
func Wire(store *repository.Store, editor domain.Editor, tempDir string) Services {
	tx := repository.NewTransactor(store)
	tasks := repository.NewTaskRepository(store)
	projects := repository.NewProjectRepository(store)
	git := gitrepo.New()
	return Services{
		Store:    store,
		Tasks:    usecase.NewTaskUsecase(tx, tasks, projects, git),
		Projects: usecase.NewProjectUsecase(tx, tasks, projects, git),
		Edit:     usecase.NewEditUsecase(tx, tasks, projects, git, editor, tempDir),
		Backup:   usecase.NewBackupUsecase(repository.NewBackupper(store)),
		TaskRepo: tasks,
	}
}

// FakeEditor edits a file by calling Fn with its contents and writing back
// what Fn returns.
type FakeEditor struct {
	Fn func(content string) string
	// Paths are the files it was asked to edit.
	Paths []string
}

// Edit implements domain.Editor.
func (e *FakeEditor) Edit(_ context.Context, path string) error {
	e.Paths = append(e.Paths, path)
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if e.Fn == nil {
		return nil
	}
	return os.WriteFile(path, []byte(e.Fn(string(content))), 0o600)
}
