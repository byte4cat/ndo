package usecase_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/testutil"
	"github.com/byte4cat/ndo/internal/usecase"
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

// add is a helper that adds a task and fails the test on error.
func add(t *testing.T, s *testutil.Services, clock *testutil.Clock, dir string, target usecase.AddTarget, text string) domain.Task {
	t.Helper()
	task, err := s.Tasks.Add(context.Background(), usecase.AddInput{
		Dir: dir, Text: text, Target: target, Actor: domain.Actor_Human, Now: clock.Now(),
	})
	require.NoError(t, err)
	return task
}

func texts(result usecase.ListResult) []string {
	var out []string
	for _, g := range result.Groups {
		for _, task := range g.Tasks {
			out = append(out, task.Text)
		}
	}
	return out
}

func TestTaskUsecase_Add(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	outside := t.TempDir()
	detached := testutil.NewRepoWithCommit(t, "detached")
	testutil.Git(t, detached, "checkout", "-q", "--detach")

	testCases := []struct {
		Name          string
		Dir           string
		Target        usecase.AddTarget
		ExpectProject bool
		ExpectBranch  domain.Branch
	}{
		{Name: "repo default is shared in project", Dir: repo, Target: usecase.AddTarget_Default, ExpectProject: true},
		{Name: "--branch is the current branch", Dir: repo, Target: usecase.AddTarget_Branch, ExpectProject: true, ExpectBranch: "main"},
		{Name: "--inbox in a repo", Dir: repo, Target: usecase.AddTarget_Inbox},
		{Name: "outside a repo goes to the inbox", Dir: outside, Target: usecase.AddTarget_Default},
		{Name: "detached HEAD shared task is fine", Dir: detached, Target: usecase.AddTarget_Default, ExpectProject: true},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			task := add(t, s, clock, tc.Dir, tc.Target, "  "+tc.Name+"  ")
			assert.Equal(t, tc.Name, task.Text)
			assert.Equal(t, tc.ExpectProject, task.ProjectID != domain.ProjectID_Inbox)
			assert.Equal(t, tc.ExpectBranch, task.Branch)
			assert.NotZero(t, task.ShortID)
		})
	}

	errorCases := []struct {
		Name     string
		Dir      string
		Target   usecase.AddTarget
		Text     string
		Expected error
	}{
		{Name: "--branch outside a repo", Dir: outside, Target: usecase.AddTarget_Branch, Text: "x", Expected: domain.ErrNotRepository},
		{Name: "--branch on detached HEAD", Dir: detached, Target: usecase.AddTarget_Branch, Text: "x", Expected: domain.ErrDetachedHead},
		{Name: "repo without commits", Dir: testutil.NewRepo(t, "fresh"), Target: usecase.AddTarget_Default, Text: "x", Expected: domain.ErrNoCommits},
		{Name: "empty text", Dir: repo, Target: usecase.AddTarget_Default, Text: "   ", Expected: domain.ErrInvalidInput},
	}
	for i, tc := range errorCases {
		t.Run(fmt.Sprintf("ERROR CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			_, err := s.Tasks.Add(ctx, usecase.AddInput{
				Dir: tc.Dir, Text: tc.Text, Target: tc.Target, Actor: domain.Actor_Human, Now: clock.Now(),
			})
			assert.ErrorIs(t, err, tc.Expected)
		})
	}

	t.Run("repo without commits can still use the inbox", func(t *testing.T) {
		task := add(t, s, clock, testutil.NewRepo(t, "fresh"), usecase.AddTarget_Inbox, "inbox")
		assert.Equal(t, domain.ProjectID_Inbox, task.ProjectID)
	})
}

func TestTaskUsecase_ProjectIdentity(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	wt := filepath.Join(t.TempDir(), "wt")
	testutil.Git(t, repo, "worktree", "add", "-q", "-b", "feature", wt)
	clone := filepath.Join(t.TempDir(), "elsewhere")
	testutil.Git(t, repo, "clone", "-q", repo, clone)

	t.Run("listing does not create a project", func(t *testing.T) {
		_, err := s.Tasks.ListRenumbered(ctx, usecase.ListInput{Dir: repo})
		require.NoError(t, err)
		list, err := s.Projects.List(ctx)
		require.NoError(t, err)
		assert.Empty(t, list.Projects)
	})

	first := add(t, s, clock, repo, usecase.AddTarget_Default, "from main checkout")
	fromWorktree := add(t, s, clock, wt, usecase.AddTarget_Default, "from worktree")
	fromClone := add(t, s, clock, clone, usecase.AddTarget_Default, "from clone")

	t.Run("worktree and clone share the project", func(t *testing.T) {
		assert.Equal(t, first.ProjectID, fromWorktree.ProjectID)
		assert.Equal(t, first.ProjectID, fromClone.ProjectID)
		list, err := s.Projects.List(ctx)
		require.NoError(t, err)
		require.Len(t, list.Projects, 1)
		assert.Equal(t, 3, list.Projects[0].PendingCount)
	})
}

func TestTaskUsecase_List(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	other := testutil.NewRepoWithCommit(t, "other")

	add(t, s, clock, repo, usecase.AddTarget_Default, "shared")
	add(t, s, clock, repo, usecase.AddTarget_Branch, "on main")
	testutil.Git(t, repo, "checkout", "-q", "-b", "feature")
	add(t, s, clock, repo, usecase.AddTarget_Branch, "on feature")
	testutil.Git(t, repo, "checkout", "-q", "main")
	done := add(t, s, clock, repo, usecase.AddTarget_Default, "finished")
	_, err := s.Tasks.Done(ctx, usecase.TaskRefs{Refs: []string{string(done.ID)}, Scope: usecase.ListScope_Everywhere}, clock.Now())
	require.NoError(t, err)
	add(t, s, clock, repo, usecase.AddTarget_Inbox, "inbox")
	add(t, s, clock, other, usecase.AddTarget_Default, "other project")

	testCases := []struct {
		Name     string
		Input    usecase.ListInput
		Expected []string
	}{
		{Name: "default is shared and current branch", Input: usecase.ListInput{Dir: repo},
			Expected: []string{"shared", "on main"}},
		{Name: "--all adds other branches", Input: usecase.ListInput{Dir: repo, AllBranches: true},
			Expected: []string{"shared", "on main", "on feature"}},
		{Name: "--done adds completed", Input: usecase.ListInput{Dir: repo, IncludeDone: true},
			Expected: []string{"shared", "on main", "finished"}},
		{Name: "--inbox", Input: usecase.ListInput{Dir: repo, Scope: usecase.ListScope_Inbox},
			Expected: []string{"inbox"}},
		{Name: "outside a repo is the inbox", Input: usecase.ListInput{Dir: t.TempDir()},
			Expected: []string{"inbox"}},
		{Name: "--everywhere", Input: usecase.ListInput{Dir: repo, Scope: usecase.ListScope_Everywhere},
			Expected: []string{"other project", "shared", "on main", "on feature", "inbox"}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			result, err := s.Tasks.List(ctx, tc.Input)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.Expected, texts(result))
		})
	}

	t.Run("everywhere groups by project, inbox last", func(t *testing.T) {
		result, err := s.Tasks.List(ctx, usecase.ListInput{Scope: usecase.ListScope_Everywhere})
		require.NoError(t, err)
		require.Len(t, result.Groups, 3)
		assert.True(t, result.Groups[2].IsInbox)
	})
}

func TestTaskUsecase_ShortIDs(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repoA := testutil.NewRepoWithCommit(t, "a")
	repoB := testutil.NewRepoWithCommit(t, "b")

	a1 := add(t, s, clock, repoA, usecase.AddTarget_Default, "a1")
	b1 := add(t, s, clock, repoB, usecase.AddTarget_Default, "b1")
	inbox := add(t, s, clock, repoA, usecase.AddTarget_Inbox, "inbox")
	a2 := add(t, s, clock, repoA, usecase.AddTarget_Default, "a2")

	t.Run("numbers are global across projects and inbox", func(t *testing.T) {
		assert.Equal(t, []domain.ShortID{1, 2, 3, 4}, []domain.ShortID{a1.ShortID, b1.ShortID, inbox.ShortID, a2.ShortID})
	})

	_, err := s.Tasks.Remove(ctx, usecase.TaskRefs{Refs: []string{"2"}, Scope: usecase.ListScope_Everywhere})
	require.NoError(t, err)
	_, err = s.Tasks.Done(ctx, usecase.TaskRefs{Refs: []string{"1"}, Scope: usecase.ListScope_Everywhere}, clock.Now())
	require.NoError(t, err)

	t.Run("JSON listing does not renumber", func(t *testing.T) {
		_, err := s.Tasks.List(ctx, usecase.ListInput{Dir: repoA})
		require.NoError(t, err)
		got, err := s.TaskRepo.Get(ctx, a2.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ShortID(4), got.ShortID)
	})

	t.Run("done task keeps its number until the next listing", func(t *testing.T) {
		undone, err := s.Tasks.Undo(ctx, usecase.TaskRefs{Refs: []string{"1"}, Scope: usecase.ListScope_Everywhere})
		require.NoError(t, err)
		require.Len(t, undone, 1)
		assert.Equal(t, a1.ID, undone[0].ID)
		assert.False(t, undone[0].IsDone())
		_, err = s.Tasks.Done(ctx, usecase.TaskRefs{Refs: []string{"1"}, Scope: usecase.ListScope_Everywhere}, clock.Now())
		require.NoError(t, err)
	})

	t.Run("a person's listing renumbers pending tasks from 1", func(t *testing.T) {
		result, err := s.Tasks.ListRenumbered(ctx, usecase.ListInput{Dir: repoA})
		require.NoError(t, err)
		require.Len(t, result.Groups[0].Tasks, 1)
		assert.Equal(t, domain.ShortID(2), result.Groups[0].Tasks[0].ShortID, "a2 follows inbox")

		gotInbox, err := s.TaskRepo.Get(ctx, inbox.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ShortID(1), gotInbox.ShortID)
		gotDone, err := s.TaskRepo.Get(ctx, a1.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ShortID(0), gotDone.ShortID)
	})

	t.Run("new task takes the next number", func(t *testing.T) {
		task := add(t, s, clock, repoA, usecase.AddTarget_Default, "a3")
		assert.Equal(t, domain.ShortID(3), task.ShortID)
	})

	t.Run("undo of a task without a number gives it one", func(t *testing.T) {
		undone, err := s.Tasks.Undo(ctx, usecase.TaskRefs{Refs: []string{string(a1.ID)}, Scope: usecase.ListScope_Everywhere})
		require.NoError(t, err)
		assert.Equal(t, domain.ShortID(4), undone[0].ShortID)
	})
}

func TestTaskUsecase_Refs(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	dir := t.TempDir()
	first := add(t, s, clock, dir, usecase.AddTarget_Inbox, "first")
	second := add(t, s, clock, dir, usecase.AddTarget_Inbox, "second")

	// Two ids with a common prefix, to test ambiguity.
	twinA := domain.Task{ID: "beef0001-0000-4000-8000-000000000000", Text: "twin a", Actor: domain.Actor_Human, CreatedAt: clock.Now()}
	twinB := domain.Task{ID: "beef0002-0000-4000-8000-000000000000", Text: "twin b", Actor: domain.Actor_Human, CreatedAt: clock.Now()}
	require.NoError(t, s.TaskRepo.Create(ctx, twinA))
	require.NoError(t, s.TaskRepo.Create(ctx, twinB))

	testCases := []struct {
		Name     string
		Refs     []string
		Expected []domain.TaskID
	}{
		{Name: "short id", Refs: []string{"1"}, Expected: []domain.TaskID{first.ID}},
		{Name: "uuid prefix, upper case", Refs: []string{strings.ToUpper(string(second.ID[:6]))}, Expected: []domain.TaskID{second.ID}},
		{Name: "full uuid", Refs: []string{string(first.ID)}, Expected: []domain.TaskID{first.ID}},
		{Name: "same task twice is done once", Refs: []string{"1", string(first.ID)}, Expected: []domain.TaskID{first.ID}},
		{Name: "unique longer prefix", Refs: []string{"beef0002"}, Expected: []domain.TaskID{twinB.ID}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			done, err := s.Tasks.Done(ctx, usecase.TaskRefs{Refs: tc.Refs, Scope: usecase.ListScope_Everywhere}, clock.Now())
			require.NoError(t, err)
			var ids []domain.TaskID
			for _, task := range done {
				ids = append(ids, task.ID)
			}
			assert.Equal(t, tc.Expected, ids)
			_, err = s.Tasks.Undo(ctx, usecase.TaskRefs{Refs: tc.Refs, Scope: usecase.ListScope_Everywhere})
			require.NoError(t, err)
		})
	}

	errorCases := []struct {
		Name     string
		Refs     []string
		Expected error
	}{
		{Name: "unknown number", Refs: []string{"99"}, Expected: domain.ErrTaskNotFound},
		{Name: "prefix too short", Refs: []string{"abc"}, Expected: domain.ErrInvalidInput},
		{Name: "not hex", Refs: []string{"zzzz"}, Expected: domain.ErrInvalidInput},
		{Name: "unknown prefix", Refs: []string{"ffffffff"}, Expected: domain.ErrTaskNotFound},
		{Name: "ambiguous prefix", Refs: []string{"beef"}, Expected: domain.ErrAmbiguousRef},
		{Name: "one bad ref of several", Refs: []string{"1", "99"}, Expected: domain.ErrTaskNotFound},
	}
	for i, tc := range errorCases {
		t.Run(fmt.Sprintf("ERROR CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			_, err := s.Tasks.Done(ctx, usecase.TaskRefs{Refs: tc.Refs, Scope: usecase.ListScope_Everywhere}, clock.Now())
			assert.ErrorIs(t, err, tc.Expected)
		})
	}

	t.Run("a bad ref leaves the good ones untouched", func(t *testing.T) {
		_, err := s.Tasks.Remove(ctx, usecase.TaskRefs{Refs: []string{"1", "2", "nope0000"}, Scope: usecase.ListScope_Everywhere})
		require.Error(t, err)
		for _, id := range []domain.TaskID{first.ID, second.ID} {
			_, err = s.TaskRepo.Get(ctx, id)
			assert.NoError(t, err)
		}
	})
}

func TestTaskUsecase_Branches(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")

	testutil.Git(t, repo, "checkout", "-q", "-b", "gone")
	add(t, s, clock, repo, usecase.AddTarget_Branch, "on gone 1")
	add(t, s, clock, repo, usecase.AddTarget_Branch, "on gone 2")
	testutil.Git(t, repo, "checkout", "-q", "-b", "alive")
	add(t, s, clock, repo, usecase.AddTarget_Branch, "on alive")
	testutil.Git(t, repo, "checkout", "-q", "main")
	testutil.Git(t, repo, "branch", "-q", "-D", "gone")

	t.Run("deleted branch with pending tasks is reported", func(t *testing.T) {
		result, err := s.Tasks.List(ctx, usecase.ListInput{Dir: repo})
		require.NoError(t, err)
		assert.Equal(t, []domain.Branch{"gone"}, result.StaleBranches)
	})

	t.Run("share makes them shared", func(t *testing.T) {
		shared, err := s.Tasks.ShareBranch(ctx, repo, "gone")
		require.NoError(t, err)
		assert.Len(t, shared, 2)
		result, err := s.Tasks.List(ctx, usecase.ListInput{Dir: repo})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"on gone 1", "on gone 2"}, texts(result))
		assert.Empty(t, result.StaleBranches)
	})

	t.Run("drop deletes them", func(t *testing.T) {
		dropped, err := s.Tasks.DropBranch(ctx, repo, "alive")
		require.NoError(t, err)
		assert.Len(t, dropped, 1)
		result, err := s.Tasks.List(ctx, usecase.ListInput{Dir: repo, AllBranches: true})
		require.NoError(t, err)
		assert.NotContains(t, texts(result), "on alive")
	})

	t.Run("outside a repository", func(t *testing.T) {
		_, err := s.Tasks.ShareBranch(ctx, t.TempDir(), "x")
		assert.ErrorIs(t, err, domain.ErrNotRepository)
	})

	t.Run("blank branch name", func(t *testing.T) {
		_, err := s.Tasks.DropBranch(ctx, repo, " ")
		assert.ErrorIs(t, err, domain.ErrInvalidInput)
	})
}

// TestTaskUsecase_ConcurrentAdds runs many writers, each with its own
// connection pool as separate processes would have, against one database.
func TestTaskUsecase_ConcurrentAdds(t *testing.T) {
	ctx := context.Background()
	dbPath := testutil.DBPath(t)
	repo := testutil.NewRepoWithCommit(t, "proj")

	const writers = 6
	const perWriter = 5
	services := make([]*testutil.Services, writers)
	for i := range services {
		services[i] = testutil.NewServices(t, dbPath, &testutil.FakeEditor{})
	}

	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i, s := range services {
		wg.Go(func() {
			clock := testutil.NewClock()
			for j := range perWriter {
				target := usecase.AddTarget_Default
				if j%2 == 1 {
					target = usecase.AddTarget_Inbox
				}
				if _, err := s.Tasks.Add(ctx, usecase.AddInput{
					Dir: repo, Text: fmt.Sprintf("w%d-%d", i, j), Target: target, Actor: domain.Actor_Agent, Now: clock.Now(),
				}); err != nil {
					errs[i] = err
					return
				}
				// A person listing at the same time renumbers everything.
				if j == 2 {
					if _, err := s.Tasks.ListRenumbered(ctx, usecase.ListInput{Dir: repo}); err != nil {
						errs[i] = err
						return
					}
				}
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "writer %d", i)
	}

	result, err := services[0].Tasks.List(ctx, usecase.ListInput{Scope: usecase.ListScope_Everywhere})
	require.NoError(t, err)
	seen := map[domain.ShortID]string{}
	total := 0
	for _, g := range result.Groups {
		for _, task := range g.Tasks {
			total++
			require.NotZero(t, task.ShortID, task.Text)
			if prev, dup := seen[task.ShortID]; dup {
				t.Fatalf("tasks %q and %q share number %d", prev, task.Text, task.ShortID)
			}
			seen[task.ShortID] = task.Text
		}
	}
	assert.Equal(t, writers*perWriter, total)

	list, err := services[0].Projects.List(ctx)
	require.NoError(t, err)
	assert.Len(t, list.Projects, 1, "the repository must become exactly one project")
}

func TestTaskUsecase_Add_Description(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()

	testCases := []struct {
		Name        string
		Description string
		Expected    string
	}{
		{Name: "none", Description: "", Expected: ""},
		{Name: "checklist keeps its indentation", Description: "why\n\n- [ ] one\n  - [ ] nested", Expected: "why\n\n- [ ] one\n  - [ ] nested"},
		{Name: "outer blank lines and trailing spaces go", Description: "\n\r\nbody  \r\n\n", Expected: "body"},
		{Name: "only whitespace is none", Description: " \n\t\n", Expected: ""},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			task, err := s.Tasks.Add(ctx, usecase.AddInput{
				Dir: t.TempDir(), Text: "title", Description: tc.Description,
				Target: usecase.AddTarget_Inbox, Actor: domain.Actor_Human, Now: clock.Now(),
			})
			require.NoError(t, err)
			assert.Equal(t, tc.Expected, task.Description)
			stored, err := s.TaskRepo.Get(ctx, task.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.Expected, stored.Description)
		})
	}
}

func TestTaskUsecase_Show(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	inProject := add(t, s, clock, repo, usecase.AddTarget_Default, "in project")
	inInbox := add(t, s, clock, repo, usecase.AddTarget_Inbox, "in inbox")

	testCases := []struct {
		Name     string
		Refs     usecase.TaskRefs
		Expected domain.TaskID
		Err      error
	}{
		{Name: "number on the list", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"1"}}, Expected: inProject.ID},
		{Name: "number off the list", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"2"}}, Err: domain.ErrTaskNotFound},
		{Name: "number with -i", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"2"}, Scope: usecase.ListScope_Inbox}, Expected: inInbox.ID},
		{Name: "number with -e", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"2"}, Scope: usecase.ListScope_Everywhere}, Expected: inInbox.ID},
		{Name: "uuid reaches any list", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{string(inInbox.ID)}}, Expected: inInbox.ID},
		{Name: "-i refuses a project task", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{string(inProject.ID)}, Scope: usecase.ListScope_Inbox}, Err: domain.ErrTaskNotFound},
		{Name: "two tasks", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"1", "2"}, Scope: usecase.ListScope_Everywhere}, Err: domain.ErrInvalidInput},
		{Name: "unknown", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{"99"}}, Err: domain.ErrTaskNotFound},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			shown, err := s.Tasks.Show(ctx, tc.Refs)
			if tc.Err != nil {
				assert.ErrorIs(t, err, tc.Err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.Expected, shown.Task.ID)
			assert.Equal(t, shown.Task.ProjectID, shown.Project.ID, "the project comes with the task")
		})
	}
}

func TestTaskUsecase_Update(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	ptr := func(s string) *string { return &s }

	newTask := func(t *testing.T) domain.Task {
		t.Helper()
		task, err := s.Tasks.Add(ctx, usecase.AddInput{
			Dir: repo, Text: "title", Description: "body", Target: usecase.AddTarget_Default,
			Actor: domain.Actor_Human, Now: clock.Now(),
		})
		require.NoError(t, err)
		return task
	}

	testCases := []struct {
		Name                string
		Title, Description  *string
		ExpectedTitle       string
		ExpectedDescription string
	}{
		{Name: "title only", Title: ptr("  new title "), ExpectedTitle: "new title", ExpectedDescription: "body"},
		{Name: "description only", Description: ptr("- [x] step\n"), ExpectedTitle: "title", ExpectedDescription: "- [x] step"},
		{Name: "both", Title: ptr("t"), Description: ptr("d"), ExpectedTitle: "t", ExpectedDescription: "d"},
		{Name: "empty description clears it", Description: ptr(""), ExpectedTitle: "title", ExpectedDescription: ""},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			task := newTask(t)
			updated, err := s.Tasks.Update(ctx, usecase.UpdateInput{
				Task: usecase.TaskRefs{Dir: repo, Refs: []string{string(task.ID)}}, Title: tc.Title, Description: tc.Description,
			})
			require.NoError(t, err)
			stored, err := s.TaskRepo.Get(ctx, task.ID)
			require.NoError(t, err)
			assert.Equal(t, updated, stored)
			assert.Equal(t, tc.ExpectedTitle, stored.Text)
			assert.Equal(t, tc.ExpectedDescription, stored.Description)
			assert.Equal(t, task.Actor, stored.Actor, "the creator stays")
		})
	}

	t.Run("an agent may update a person's task", func(t *testing.T) {
		task := newTask(t)
		_, err := s.Tasks.Update(ctx, usecase.UpdateInput{
			Task: usecase.TaskRefs{Dir: repo, Refs: []string{string(task.ID)}}, Description: ptr("by agent"),
		})
		require.NoError(t, err)
	})

	inbox := add(t, s, clock, repo, usecase.AddTarget_Inbox, "inbox task")
	_, err := s.Tasks.ListRenumbered(ctx, usecase.ListInput{Scope: usecase.ListScope_Everywhere})
	require.NoError(t, err)
	inbox, err = s.TaskRepo.Get(ctx, inbox.ID)
	require.NoError(t, err)
	inboxNumber := strconv.Itoa(int(inbox.ShortID))

	errorCases := []struct {
		Name     string
		Input    usecase.UpdateInput
		Expected error
	}{
		{Name: "nothing to update", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{"1"}}}, Expected: domain.ErrInvalidInput},
		{Name: "empty title", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{"1"}}, Title: ptr("  ")}, Expected: domain.ErrInvalidInput},
		{Name: "title with a newline", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{"1"}}, Title: ptr("one\ntwo")}, Expected: domain.ErrInvalidInput},
		{Name: "title with a carriage return", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{"1"}}, Title: ptr("one\rtwo")}, Expected: domain.ErrInvalidInput},
		{Name: "number of another list", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{inboxNumber}}, Title: ptr("x")}, Expected: domain.ErrTaskNotFound},
		{Name: "unknown task", Input: usecase.UpdateInput{Task: usecase.TaskRefs{Dir: repo, Refs: []string{"999"}}, Title: ptr("x")}, Expected: domain.ErrTaskNotFound},
	}
	for i, tc := range errorCases {
		t.Run(fmt.Sprintf("ERROR CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			_, err := s.Tasks.Update(ctx, tc.Input)
			assert.ErrorIs(t, err, tc.Expected)
		})
	}

	t.Run("the same number reaches it with -i", func(t *testing.T) {
		updated, err := s.Tasks.Update(ctx, usecase.UpdateInput{
			Task: usecase.TaskRefs{Dir: repo, Refs: []string{inboxNumber}, Scope: usecase.ListScope_Inbox}, Title: ptr("renamed"),
		})
		require.NoError(t, err)
		assert.Equal(t, inbox.ID, updated.ID)
		assert.Equal(t, "renamed", updated.Text)
	})
}

func TestTaskUsecase_Add_TitleIsOneLine(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()

	testCases := []struct {
		Name     string
		Text     string
		Expected error
	}{
		{Name: "one line", Text: "fine"},
		{Name: "surrounding newlines are trimmed", Text: "\nfine\r\n"},
		{Name: "newline inside", Text: "one\ntwo", Expected: domain.ErrInvalidInput},
		{Name: "carriage return inside", Text: "one\rtwo", Expected: domain.ErrInvalidInput},
		{Name: "empty", Text: " \n ", Expected: domain.ErrInvalidInput},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			task, err := s.Tasks.Add(ctx, usecase.AddInput{
				Dir: t.TempDir(), Text: tc.Text, Target: usecase.AddTarget_Inbox, Actor: domain.Actor_Human, Now: clock.Now(),
			})
			if tc.Expected != nil {
				assert.ErrorIs(t, err, tc.Expected)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "fine", task.Text)
		})
	}

	t.Run("a refused title adds nothing", func(t *testing.T) {
		before, err := s.TaskRepo.List(ctx, domain.TaskQuery{AllProjects: true, AllBranches: true, IncludeDone: true})
		require.NoError(t, err)
		_, err = s.Tasks.Add(ctx, usecase.AddInput{
			Dir: t.TempDir(), Text: "a\nb", Target: usecase.AddTarget_Inbox, Actor: domain.Actor_Human, Now: clock.Now(),
		})
		require.Error(t, err)
		after, err := s.TaskRepo.List(ctx, domain.TaskQuery{AllProjects: true, AllBranches: true, IncludeDone: true})
		require.NoError(t, err)
		assert.Len(t, after, len(before))
	})
}

func TestTaskUsecase_StartStop(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	dir := t.TempDir()
	byID := func(task domain.Task) usecase.TaskRefs {
		return usecase.TaskRefs{Dir: dir, Refs: []string{string(task.ID)}}
	}
	get := func(t *testing.T, task domain.Task) domain.Task {
		t.Helper()
		got, err := s.TaskRepo.Get(ctx, task.ID)
		require.NoError(t, err)
		return got
	}

	task := add(t, s, clock, dir, usecase.AddTarget_Inbox, "work")
	assert.Equal(t, domain.TaskStatus_Pending, task.Status())

	startedAt := clock.Now()
	started, err := s.Tasks.Start(ctx, byID(task), domain.Actor_Agent, startedAt)
	require.NoError(t, err)
	require.Len(t, started, 1)
	got := get(t, task)
	assert.Equal(t, domain.TaskStatus_InProgress, got.Status())
	assert.Equal(t, startedAt.UTC(), got.StartedAt)
	assert.Equal(t, domain.Actor_Agent, got.StartedBy)
	assert.Equal(t, got, started[0])

	t.Run("start again changes nothing", func(t *testing.T) {
		_, err := s.Tasks.Start(ctx, byID(task), domain.Actor_Human, clock.Now())
		require.NoError(t, err)
		assert.Equal(t, got, get(t, task))
	})

	t.Run("stop makes it pending and forgets who started it", func(t *testing.T) {
		_, err := s.Tasks.Stop(ctx, byID(task))
		require.NoError(t, err)
		stopped := get(t, task)
		assert.Equal(t, domain.TaskStatus_Pending, stopped.Status())
		assert.True(t, stopped.StartedAt.IsZero())
		assert.Empty(t, stopped.StartedBy)
		_, err = s.Tasks.Stop(ctx, byID(task))
		require.NoError(t, err, "stopping a pending task changes nothing")
		assert.Equal(t, stopped, get(t, task))
	})

	t.Run("done keeps who started it; undo clears it", func(t *testing.T) {
		_, err := s.Tasks.Start(ctx, byID(task), domain.Actor_Agent, clock.Now())
		require.NoError(t, err)
		_, err = s.Tasks.Done(ctx, byID(task), clock.Now())
		require.NoError(t, err)
		done := get(t, task)
		assert.Equal(t, domain.TaskStatus_Done, done.Status())
		assert.False(t, done.StartedAt.IsZero())
		assert.Equal(t, domain.Actor_Agent, done.StartedBy)

		_, err = s.Tasks.Undo(ctx, byID(task))
		require.NoError(t, err)
		reopened := get(t, task)
		assert.Equal(t, domain.TaskStatus_Pending, reopened.Status())
		assert.True(t, reopened.StartedAt.IsZero())
		assert.Empty(t, reopened.StartedBy)
	})

	t.Run("done pending task goes straight to done", func(t *testing.T) {
		other := add(t, s, clock, dir, usecase.AddTarget_Inbox, "skip ahead")
		_, err := s.Tasks.Done(ctx, byID(other), clock.Now())
		require.NoError(t, err)
		assert.Equal(t, domain.TaskStatus_Done, get(t, other).Status())
	})

	t.Run("a done task cannot be started or stopped", func(t *testing.T) {
		done := add(t, s, clock, dir, usecase.AddTarget_Inbox, "finished")
		_, err := s.Tasks.Done(ctx, byID(done), clock.Now())
		require.NoError(t, err)
		before := get(t, done)
		for name, run := range map[string]func() error{
			"start": func() error { _, err := s.Tasks.Start(ctx, byID(done), domain.Actor_Human, clock.Now()); return err },
			"stop":  func() error { _, err := s.Tasks.Stop(ctx, byID(done)); return err },
		} {
			err := run()
			assert.ErrorIs(t, err, domain.ErrConflict, name)
			assert.ErrorContains(t, err, fmt.Sprintf("task %d is done; undo it first", before.ShortID), name)
			assert.Equal(t, before, get(t, done), name)
		}
	})

	t.Run("several tasks: all or nothing, every refusal reported", func(t *testing.T) {
		a := add(t, s, clock, dir, usecase.AddTarget_Inbox, "a")
		b := add(t, s, clock, dir, usecase.AddTarget_Inbox, "b")
		c := add(t, s, clock, dir, usecase.AddTarget_Inbox, "c")
		for _, done := range []domain.Task{b, c} {
			_, err := s.Tasks.Done(ctx, byID(done), clock.Now())
			require.NoError(t, err)
		}
		refs := usecase.TaskRefs{Dir: dir, Refs: []string{string(a.ID), string(b.ID), string(c.ID)}}
		_, err := s.Tasks.Start(ctx, refs, domain.Actor_Human, clock.Now())
		require.ErrorIs(t, err, domain.ErrConflict)
		assert.ErrorContains(t, err, "task "+strconv.Itoa(int(b.ShortID))+" is done")
		assert.ErrorContains(t, err, "task "+strconv.Itoa(int(c.ShortID))+" is done")
		assert.Equal(t, domain.TaskStatus_Pending, get(t, a).Status(), "the startable task is not started either")

		_, err = s.Tasks.Start(ctx, usecase.TaskRefs{Dir: dir, Refs: []string{string(a.ID), "ffff0000"}}, domain.Actor_Human, clock.Now())
		assert.ErrorIs(t, err, domain.ErrTaskNotFound)
		assert.Equal(t, domain.TaskStatus_Pending, get(t, a).Status())
	})
}

func TestTaskUsecase_StartStop_Reach(t *testing.T) {
	ctx := context.Background()
	s := testutil.NewServices(t, testutil.DBPath(t), &testutil.FakeEditor{})
	clock := testutil.NewClock()
	repo := testutil.NewRepoWithCommit(t, "proj")
	inProject := add(t, s, clock, repo, usecase.AddTarget_Default, "in project")
	inInbox := add(t, s, clock, repo, usecase.AddTarget_Inbox, "in inbox")
	number := func(task domain.Task) string { return strconv.Itoa(int(task.ShortID)) }

	testCases := []struct {
		Name string
		Refs usecase.TaskRefs
		Err  error
	}{
		{Name: "number on the list", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{number(inProject)}}},
		{Name: "inbox number from the repository", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{number(inInbox)}}, Err: domain.ErrTaskNotFound},
		{Name: "inbox number with -i", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{number(inInbox)}, Scope: usecase.ListScope_Inbox}},
		{Name: "inbox number with -e", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{number(inInbox)}, Scope: usecase.ListScope_Everywhere}},
		{Name: "uuid reaches any list", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{string(inInbox.ID)}}},
		{Name: "-i refuses a project task", Refs: usecase.TaskRefs{Dir: repo, Refs: []string{string(inProject.ID)}, Scope: usecase.ListScope_Inbox}, Err: domain.ErrTaskNotFound},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			_, err := s.Tasks.Start(ctx, tc.Refs, domain.Actor_Human, clock.Now())
			if tc.Err != nil {
				assert.ErrorIs(t, err, tc.Err)
			} else {
				assert.NoError(t, err)
			}
			_, err = s.Tasks.Stop(ctx, tc.Refs)
			if tc.Err != nil {
				assert.ErrorIs(t, err, tc.Err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
