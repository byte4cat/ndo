package usecase_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/testutil"
	"github.com/byte4cat/ndo/internal/usecase"
)

func TestProjectUsecase_List(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	testutil.Git(t, repo, "remote", "add", "origin", "https://bot:secret@example.com/proj.git")

	add(t, s, clock, repo, usecase.AddTarget_Default, "one")
	add(t, s, clock, repo, usecase.AddTarget_Default, "two")
	add(t, s, clock, repo, usecase.AddTarget_Inbox, "inbox")

	list, err := s.Projects.List(ctx)
	require.NoError(t, err)
	require.Len(t, list.Projects, 1)
	p := list.Projects[0]
	assert.Equal(t, "proj", p.Project.Name())
	assert.Equal(t, repo, p.Project.Path)
	assert.Equal(t, "https://example.com/proj.git", p.Project.RemoteURL)
	assert.Equal(t, 2, p.PendingCount)
	assert.Equal(t, 1, list.InboxPending)
}

func TestProjectUsecase_Split(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	upstream := testutil.NewRepoWithCommit(t, "upstream")
	fork := filepath.Join(t.TempDir(), "fork")
	testutil.Git(t, upstream, "clone", "-q", upstream, fork)

	upstreamTask := add(t, s, clock, upstream, usecase.AddTarget_Default, "upstream task")
	forkBefore := add(t, s, clock, fork, usecase.AddTarget_Default, "added in fork before split")
	require.Equal(t, upstreamTask.ProjectID, forkBefore.ProjectID, "a fork shares the root commit")

	project, err := s.Projects.Split(ctx, fork, clock.Now())
	require.NoError(t, err)
	assert.NotEqual(t, upstreamTask.ProjectID, project.ID)

	t.Run("fork starts empty", func(t *testing.T) {
		result, err := s.Tasks.List(ctx, usecase.ListInput{Dir: fork})
		require.NoError(t, err)
		assert.Empty(t, texts(result))
	})

	t.Run("fork and upstream add to their own projects", func(t *testing.T) {
		forkTask := add(t, s, clock, fork, usecase.AddTarget_Default, "fork task")
		assert.Equal(t, project.ID, forkTask.ProjectID)
		upTask := add(t, s, clock, upstream, usecase.AddTarget_Default, "another upstream task")
		assert.Equal(t, upstreamTask.ProjectID, upTask.ProjectID)
	})

	t.Run("splitting twice is refused", func(t *testing.T) {
		_, err := s.Projects.Split(ctx, fork, clock.Now())
		assert.ErrorIs(t, err, domain.ErrConflict)
	})

	t.Run("outside a repository", func(t *testing.T) {
		_, err := s.Projects.Split(ctx, t.TempDir(), clock.Now())
		assert.ErrorIs(t, err, domain.ErrNotRepository)
	})
}

func TestProjectUsecase_Relink(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	old := add(t, s, clock, repo, usecase.AddTarget_Default, "before rewrite")

	// Rewrite history: a new root commit replaces the old one.
	testutil.Git(t, repo, "checkout", "-q", "--orphan", "rewritten")
	testutil.Commit(t, repo, "rewritten root")
	testutil.Git(t, repo, "branch", "-q", "-M", "main")
	auto := add(t, s, clock, repo, usecase.AddTarget_Default, "after rewrite")
	require.NotEqual(t, old.ProjectID, auto.ProjectID, "the new root is a new project until relinked")

	result, err := s.Projects.Relink(ctx, repo, string(old.ProjectID[:8]))
	require.NoError(t, err)
	assert.Equal(t, old.ProjectID, result.Project.ID)
	assert.Equal(t, auto.ProjectID, result.Merged.ID)
	assert.Equal(t, 1, result.MovedTasks)

	t.Run("checkout now lists both tasks", func(t *testing.T) {
		list, err := s.Tasks.List(ctx, usecase.ListInput{Dir: repo})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"before rewrite", "after rewrite"}, texts(list))
	})

	t.Run("auto-created project is gone", func(t *testing.T) {
		list, err := s.Projects.List(ctx)
		require.NoError(t, err)
		require.Len(t, list.Projects, 1)
		assert.Equal(t, old.ProjectID, list.Projects[0].Project.ID)
	})

	t.Run("another clone of the rewritten history finds the project", func(t *testing.T) {
		clone := filepath.Join(t.TempDir(), "clone")
		testutil.Git(t, repo, "clone", "-q", repo, clone)
		task := add(t, s, clock, clone, usecase.AddTarget_Default, "from clone")
		assert.Equal(t, old.ProjectID, task.ProjectID)
	})

	errorCases := []struct {
		Name     string
		Prefix   string
		Expected error
	}{
		{Name: "already linked", Prefix: string(old.ProjectID[:8]), Expected: domain.ErrConflict},
		{Name: "unknown project", Prefix: "ffffffff", Expected: domain.ErrProjectNotFound},
		{Name: "prefix too short", Prefix: "ab", Expected: domain.ErrInvalidInput},
	}
	for _, tc := range errorCases {
		t.Run(tc.Name, func(t *testing.T) {
			_, err := s.Projects.Relink(ctx, repo, tc.Prefix)
			assert.ErrorIs(t, err, tc.Expected)
		})
	}
}

func TestProjectUsecase_Relink_SplitProject(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	upstream := testutil.NewRepoWithCommit(t, "upstream")
	fork := filepath.Join(t.TempDir(), "fork")
	testutil.Git(t, upstream, "clone", "-q", upstream, fork)
	split, err := s.Projects.Split(ctx, fork, clock.Now())
	require.NoError(t, err)
	add(t, s, clock, fork, usecase.AddTarget_Default, "fork task")

	// A second clone of the fork starts out on the upstream project.
	again := filepath.Join(t.TempDir(), "fork-again")
	testutil.Git(t, fork, "clone", "-q", fork, again)
	add(t, s, clock, again, usecase.AddTarget_Default, "landed on upstream")

	result, err := s.Projects.Relink(ctx, again, string(split.ID))
	require.NoError(t, err)
	assert.Equal(t, split.ID, result.Project.ID)

	assert.True(t, result.LinkedByConfig)
	assert.Empty(t, result.Merged.ID)

	t.Run("checkout sees the fork's tasks", func(t *testing.T) {
		list, err := s.Tasks.List(ctx, usecase.ListInput{Dir: again})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"fork task"}, texts(list))
	})

	t.Run("upstream project is left alone", func(t *testing.T) {
		list, err := s.Tasks.List(ctx, usecase.ListInput{Dir: upstream})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"landed on upstream"}, texts(list))
	})
}
