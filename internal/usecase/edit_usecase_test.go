package usecase_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/testutil"
	"github.com/byte4cat/ndo/internal/usecase"
)

// lineOf returns the document line of the task with this text.
func lineOf(t *testing.T, doc, text string) string {
	t.Helper()
	for line := range strings.Lines(doc) {
		if strings.Contains(line, "] "+text+" <!--") {
			return strings.TrimRight(line, "\n")
		}
	}
	t.Fatalf("no line for %q in:\n%s", text, doc)
	return ""
}

type editFixture struct {
	s      *testutil.Services
	editor *testutil.FakeEditor
	clock  *testutil.Clock
	repo   string
}

func newEditFixture(t *testing.T) *editFixture {
	t.Helper()
	editor := &testutil.FakeEditor{}
	f := &editFixture{
		s:      testutil.NewServices(t, testutil.DBPath(t), editor),
		editor: editor,
		clock:  testutil.NewClock(),
		repo:   testutil.NewRepoWithCommit(t, "proj"),
	}
	return f
}

func (f *editFixture) edit(t *testing.T, in usecase.EditInput, fn func(doc string) string) (usecase.EditResult, error) {
	t.Helper()
	f.editor.Fn = fn
	if in.Dir == "" {
		in.Dir = f.repo
	}
	in.Actor = domain.Actor_Human
	in.Now = f.clock.Now()
	return f.s.Edit.Edit(context.Background(), in)
}

func (f *editFixture) get(t *testing.T, id domain.TaskID) domain.Task {
	t.Helper()
	task, err := f.s.TaskRepo.Get(context.Background(), id)
	require.NoError(t, err)
	return task
}

func TestEditUsecase_Edit(t *testing.T) {
	f := newEditFixture(t)
	shared := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "shared task")
	onMain := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Branch, "main task")
	doomed := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "doomed task")

	result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
		doc = strings.Replace(doc, lineOf(t, doc, "shared task"), "- [x] shared task, reworded <!-- id:"+string(shared.ID)+" -->", 1)
		doc = strings.Replace(doc, lineOf(t, doc, "doomed task")+"\n", "", 1)
		// Move the main task to the shared section and add a new branch task.
		mainLine := lineOf(t, doc, "main task")
		doc = strings.Replace(doc, mainLine+"\n", "", 1)
		doc = strings.Replace(doc, "## shared\n", "## shared\n"+mainLine+"\n- [ ] brand new\n", 1)
		return doc + "\n## branch feature-x\n- [ ] for feature x\n"
	})
	require.NoError(t, err)
	assert.Len(t, result.Added, 2)
	assert.Len(t, result.Updated, 2)
	assert.Len(t, result.Removed, 1)
	assert.Empty(t, result.Skipped)

	testCases := []struct {
		Name     string
		Check    func(t *testing.T)
		Expected string
	}{
		{Name: "text and done changed", Check: func(t *testing.T) {
			got := f.get(t, shared.ID)
			assert.Equal(t, "shared task, reworded", got.Text)
			assert.True(t, got.IsDone())
		}},
		{Name: "moved to shared", Check: func(t *testing.T) {
			assert.Equal(t, domain.Branch_Shared, f.get(t, onMain.ID).Branch)
		}},
		{Name: "deleted line deletes the task", Check: func(t *testing.T) {
			_, err := f.s.TaskRepo.Get(context.Background(), doomed.ID)
			assert.ErrorIs(t, err, domain.ErrNotFound)
		}},
		{Name: "added lines become tasks on their section's branch", Check: func(t *testing.T) {
			byText := map[string]domain.Task{}
			for _, task := range result.Added {
				byText[task.Text] = task
			}
			assert.Equal(t, domain.Branch_Shared, byText["brand new"].Branch)
			assert.Equal(t, domain.Branch("feature-x"), byText["for feature x"].Branch)
			assert.Equal(t, shared.ProjectID, byText["brand new"].ProjectID)
			assert.NotZero(t, byText["brand new"].ShortID)
		}},
		{Name: "document was removed", Check: func(t *testing.T) {
			_, err := os.Stat(f.editor.Paths[0])
			assert.ErrorIs(t, err, os.ErrNotExist)
		}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), tc.Check)
	}
}

func TestEditUsecase_Edit_NoChanges(t *testing.T) {
	f := newEditFixture(t)
	add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "task")

	result, err := f.edit(t, usecase.EditInput{}, func(doc string) string { return doc })
	require.NoError(t, err)
	assert.True(t, result.IsEmpty())
}

func TestEditUsecase_Edit_ConcurrentChanges(t *testing.T) {
	ctx := context.Background()
	f := newEditFixture(t)
	agentDone := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "agent completes me")
	agentText := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "agent rewords me")
	deleted := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "someone deletes me")

	result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
		// While the editor is open, an agent works on the same tasks.
		_, err := f.s.Tasks.Done(ctx, usecase.TaskRefs{Refs: []string{string(agentDone.ID)}, Scope: usecase.ListScope_Everywhere}, f.clock.Now())
		require.NoError(t, err)
		changed := f.get(t, agentText.ID)
		changed.Text = "agent's new wording"
		require.NoError(t, f.s.TaskRepo.Update(ctx, changed))
		_, err = f.s.Tasks.Remove(ctx, usecase.TaskRefs{Refs: []string{string(deleted.ID)}, Scope: usecase.ListScope_Everywhere})
		require.NoError(t, err)

		// The person only marks agentText done and rewords the deleted one.
		line := lineOf(t, doc, "agent rewords me")
		doc = strings.Replace(doc, line, strings.Replace(line, "- [ ]", "- [x]", 1), 1)
		return strings.Replace(doc, "] someone deletes me", "] reworded by person", 1)
	})
	require.NoError(t, err)

	testCases := []struct {
		Name  string
		Check func(t *testing.T)
	}{
		{Name: "untouched line does not undo the agent's done", Check: func(t *testing.T) {
			assert.True(t, f.get(t, agentDone.ID).IsDone())
		}},
		{Name: "only the changed field is written", Check: func(t *testing.T) {
			got := f.get(t, agentText.ID)
			assert.True(t, got.IsDone())
			assert.Equal(t, "agent's new wording", got.Text)
		}},
		{Name: "task deleted meanwhile is skipped and reported", Check: func(t *testing.T) {
			require.Len(t, result.Skipped, 1)
			assert.Equal(t, deleted.ID, result.Skipped[0].ID)
			_, err := f.s.TaskRepo.Get(ctx, deleted.ID)
			assert.ErrorIs(t, err, domain.ErrNotFound)
		}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), tc.Check)
	}
}

func TestEditUsecase_Edit_FormatErrors(t *testing.T) {
	idPattern := regexp.MustCompile(`id:[0-9a-f-]{36}`)
	testCases := []struct {
		Name   string
		Inbox  bool
		Change func(doc string) string
	}{
		{Name: "unknown line", Change: func(doc string) string { return doc + "just some text\n" }},
		{Name: "unknown section", Change: func(doc string) string { return doc + "## todo\n" }},
		{Name: "empty task text", Change: func(doc string) string { return doc + "- [ ]   \n" }},
		{Name: "unknown id", Change: func(doc string) string {
			return doc + "- [ ] x <!-- id:00000000-0000-4000-8000-000000000000 -->\n"
		}},
		{Name: "duplicate id", Change: func(doc string) string {
			return doc + "- [ ] copy <!-- " + idPattern.FindString(doc) + " -->\n"
		}},
		{Name: "task before any section", Change: func(doc string) string {
			return "- [ ] too early\n" + doc
		}},
		{Name: "unclosed comment", Change: func(doc string) string { return doc + "<!-- oops\n" }},
		{Name: "branch section in the inbox", Inbox: true, Change: func(doc string) string { return doc + "## branch main\n" }},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			f := newEditFixture(t)
			target, scope := usecase.AddTarget_Default, usecase.EditScope_Current
			if tc.Inbox {
				target, scope = usecase.AddTarget_Inbox, usecase.EditScope_Inbox
			}
			task := add(t, f.s, f.clock, f.repo, target, "keep me")

			var edited string
			_, err := f.edit(t, usecase.EditInput{Scope: scope}, func(doc string) string {
				// Also change a valid line: it must not be applied either.
				edited = tc.Change(strings.Replace(doc, "] keep me", "] changed", 1))
				return edited
			})

			var formatErr *domain.EditFormatError
			require.ErrorAs(t, err, &formatErr)
			assert.ErrorIs(t, err, domain.ErrEditFormat)
			kept, readErr := os.ReadFile(formatErr.KeptPath)
			require.NoError(t, readErr)
			assert.Equal(t, edited, string(kept), "the person's edits are kept")
			assert.Equal(t, "keep me", f.get(t, task.ID).Text, "nothing is applied")
		})
	}
}

func TestEditUsecase_Edit_Scopes(t *testing.T) {
	f := newEditFixture(t)
	add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "shared")
	add(t, f.s, f.clock, f.repo, usecase.AddTarget_Inbox, "inbox")
	testutil.Git(t, f.repo, "checkout", "-q", "-b", "other")
	add(t, f.s, f.clock, f.repo, usecase.AddTarget_Branch, "other branch")
	testutil.Git(t, f.repo, "checkout", "-q", "main")
	done := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "done")
	_, err := f.s.Tasks.Done(context.Background(), usecase.TaskRefs{Refs: []string{string(done.ID)}, Scope: usecase.ListScope_Everywhere}, f.clock.Now())
	require.NoError(t, err)

	testCases := []struct {
		Name     string
		Input    usecase.EditInput
		Contains []string
		Excludes []string
	}{
		{Name: "default", Input: usecase.EditInput{},
			Contains: []string{"## shared", "## branch main", "] shared"},
			Excludes: []string{"] inbox", "] other branch", "] done", "## branch other"}},
		{Name: "--all", Input: usecase.EditInput{AllBranches: true},
			Contains: []string{"## branch other", "] other branch"}},
		{Name: "--done", Input: usecase.EditInput{IncludeDone: true},
			Contains: []string{"- [x] done"}},
		{Name: "--inbox", Input: usecase.EditInput{Scope: usecase.EditScope_Inbox},
			Contains: []string{"## inbox", "] inbox"},
			Excludes: []string{"## shared", "] shared"}},
		{Name: "outside a repository is the inbox", Input: usecase.EditInput{Dir: t.TempDir()},
			Contains: []string{"## inbox", "] inbox"}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			var seen string
			_, err := f.edit(t, tc.Input, func(doc string) string {
				seen = doc
				return doc
			})
			require.NoError(t, err)
			for _, s := range tc.Contains {
				assert.Contains(t, seen, s)
			}
			for _, s := range tc.Excludes {
				assert.NotContains(t, seen, s)
			}
		})
	}
}

func TestEditUsecase_Edit_NewProject(t *testing.T) {
	f := newEditFixture(t)

	result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
		return strings.Replace(doc, "## shared\n", "## shared\n- [ ] first ever\n", 1)
	})
	require.NoError(t, err)
	require.Len(t, result.Added, 1)
	assert.NotEqual(t, domain.ProjectID_Inbox, result.Added[0].ProjectID, "adding creates the project")

	t.Run("repository without commits", func(t *testing.T) {
		_, err := f.edit(t, usecase.EditInput{Dir: testutil.NewRepo(t, "fresh")}, nil)
		assert.ErrorIs(t, err, domain.ErrNoCommits)
	})
}
