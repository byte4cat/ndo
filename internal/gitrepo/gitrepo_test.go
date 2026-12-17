package gitrepo_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/gitrepo"
	"github.com/byte4cat/ndo/internal/testutil"
)

func TestMain(m *testing.M) {
	cleanup, err := testutil.IsolateGit()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func TestStripCredentials(t *testing.T) {
	testCases := []struct {
		Name     string
		Input    string
		Expected string
	}{
		{Name: "token in https", Input: "https://x-access-token:ghp_secret@github.com/a/b.git", Expected: "https://github.com/a/b.git"},
		{Name: "user only", Input: "https://neil@git.example.com/a/b.git", Expected: "https://git.example.com/a/b.git"},
		{Name: "ssh URL user", Input: "ssh://git@github.com/a/b.git", Expected: "ssh://github.com/a/b.git"},
		{Name: "scp-like kept", Input: "git@github.com:a/b.git", Expected: "git@github.com:a/b.git"},
		{Name: "plain https kept", Input: "https://github.com/a/b.git", Expected: "https://github.com/a/b.git"},
		{Name: "local path kept", Input: "/srv/git/b.git", Expected: "/srv/git/b.git"},
		{Name: "unparsable URL dropped", Input: "https://user:pa ss@host:port:bad/x", Expected: ""},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			assert.Equal(t, tc.Expected, gitrepo.StripCredentials(tc.Input))
		})
	}
}

func TestGit_Inspect(t *testing.T) {
	ctx := context.Background()
	g := gitrepo.New()

	t.Run("outside a repository", func(t *testing.T) {
		_, err := g.Inspect(ctx, t.TempDir())
		assert.ErrorIs(t, err, domain.ErrNotRepository)
	})

	t.Run("no commits", func(t *testing.T) {
		dir := testutil.NewRepo(t, "fresh")
		checkout, err := g.Inspect(ctx, dir)
		require.NoError(t, err)
		assert.False(t, checkout.HasCommits())
		assert.Equal(t, domain.Branch("main"), checkout.Branch)
	})

	t.Run("branch, remote without credentials, subfolder", func(t *testing.T) {
		dir := testutil.NewRepoWithCommit(t, "proj")
		testutil.Git(t, dir, "remote", "add", "origin", "https://me:token@example.com/proj.git")
		sub := filepath.Join(dir, "sub")
		require.NoError(t, os.Mkdir(sub, 0o700))

		checkout, err := g.Inspect(ctx, sub)
		require.NoError(t, err)
		assert.Equal(t, testutil.Git(t, dir, "rev-list", "--max-parents=0", "HEAD"), checkout.RootCommit)
		assert.Equal(t, domain.Branch("main"), checkout.Branch)
		assert.Equal(t, "https://example.com/proj.git", checkout.RemoteURL)
		assert.Equal(t, dir, checkout.MainPath)
		assert.Equal(t, sub, checkout.Dir)
	})

	t.Run("detached HEAD", func(t *testing.T) {
		dir := testutil.NewRepoWithCommit(t, "proj")
		testutil.Git(t, dir, "checkout", "-q", "--detach")
		checkout, err := g.Inspect(ctx, dir)
		require.NoError(t, err)
		assert.True(t, checkout.IsDetached())
	})

	t.Run("worktree has the main checkout's path and root", func(t *testing.T) {
		dir := testutil.NewRepoWithCommit(t, "proj")
		wt := filepath.Join(t.TempDir(), "wt")
		testutil.Git(t, dir, "worktree", "add", "-q", "-b", "feature", wt)
		main, err := g.Inspect(ctx, dir)
		require.NoError(t, err)
		linked, err := g.Inspect(ctx, wt)
		require.NoError(t, err)
		assert.Equal(t, main.RootCommit, linked.RootCommit)
		assert.Equal(t, main.MainPath, linked.MainPath)
		assert.Equal(t, domain.Branch("feature"), linked.Branch)
	})

	t.Run("several roots: smallest wins", func(t *testing.T) {
		dir := testutil.NewRepoWithCommit(t, "proj")
		testutil.Git(t, dir, "checkout", "-q", "--orphan", "other")
		testutil.Commit(t, dir, "unrelated")
		testutil.Git(t, dir, "checkout", "-q", "main")
		testutil.Git(t, dir, "merge", "-q", "--allow-unrelated-histories", "-m", "merge", "other")
		roots := []string{
			testutil.Git(t, dir, "rev-parse", "main~1"),
			testutil.Git(t, dir, "rev-parse", "other"),
		}
		checkout, err := g.Inspect(ctx, dir)
		require.NoError(t, err)
		assert.Equal(t, slices.Min(roots), checkout.RootCommit)
	})
}

func TestGit_LinkProject(t *testing.T) {
	ctx := context.Background()
	g := gitrepo.New()
	dir := testutil.NewRepoWithCommit(t, "proj")
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, dir, "worktree", "add", "-q", "-b", "feature", wt)

	require.NoError(t, g.LinkProject(ctx, wt, "0123abcd-0000-4000-8000-000000000000"))

	for _, d := range []string{dir, wt} {
		checkout, err := g.Inspect(ctx, d)
		require.NoError(t, err)
		assert.Equal(t, domain.ProjectID("0123abcd-0000-4000-8000-000000000000"), checkout.LinkedProjectID, d)
	}
}

func TestGit_LocalBranches(t *testing.T) {
	ctx := context.Background()
	g := gitrepo.New()
	dir := testutil.NewRepoWithCommit(t, "proj")
	testutil.Git(t, dir, "branch", "feature/x")

	branches, err := g.LocalBranches(ctx, dir)
	require.NoError(t, err)
	assert.ElementsMatch(t, []domain.Branch{"main", "feature/x"}, branches)
}
