package usecase_test

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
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

func TestEditUsecase_Edit_Descriptions(t *testing.T) {
	ctx := context.Background()
	f := newEditFixture(t)
	addWith := func(text, description string) domain.Task {
		t.Helper()
		task, err := f.s.Tasks.Add(ctx, usecase.AddInput{
			Dir: f.repo, Text: text, Description: description, Target: usecase.AddTarget_Default,
			Actor: domain.Actor_Human, Now: f.clock.Now(),
		})
		require.NoError(t, err)
		return task
	}
	checklist := "Why it matters.\n\n- [ ] first step\n  - [x] nested step\n- [ ] last step"
	withList := addWith("has a checklist", checklist)
	toChange := addWith("description changes", "old body")
	toClear := addWith("description goes", "remove me")
	toGain := addWith("gains a description", "")

	t.Run("rendered indented under its task", func(t *testing.T) {
		var seen string
		result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
			seen = doc
			return doc
		})
		require.NoError(t, err)
		assert.True(t, result.IsEmpty(), "an untouched document changes nothing")
		assert.Contains(t, seen, lineOf(t, seen, "has a checklist")+"\n"+
			"  Why it matters.\n\n  - [ ] first step\n    - [x] nested step\n  - [ ] last step\n")
	})

	result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
		doc = strings.Replace(doc, "  old body\n", "  new body\n  - [ ] added step\n", 1)
		doc = strings.Replace(doc, "  remove me\n", "", 1)
		doc = strings.Replace(doc, lineOf(t, doc, "gains a description")+"\n",
			lineOf(t, doc, "gains a description")+"\n  fresh body\n\n  second paragraph\n", 1)
		return doc + "- [ ] brand new\n  new task body\n  - [ ] not a task\n\n- [ ] also new\n"
	})
	require.NoError(t, err)

	testCases := []struct {
		Name  string
		Check func(t *testing.T)
	}{
		{Name: "checklist in a description stays", Check: func(t *testing.T) {
			got := f.get(t, withList.ID)
			assert.Equal(t, checklist, got.Description)
		}},
		{Name: "changed description", Check: func(t *testing.T) {
			assert.Equal(t, "new body\n- [ ] added step", f.get(t, toChange.ID).Description)
		}},
		{Name: "cleared description", Check: func(t *testing.T) {
			assert.Empty(t, f.get(t, toClear.ID).Description)
		}},
		{Name: "new description keeps its blank line", Check: func(t *testing.T) {
			assert.Equal(t, "fresh body\n\nsecond paragraph", f.get(t, toGain.ID).Description)
		}},
		{Name: "only the edited tasks are updated", Check: func(t *testing.T) {
			var ids []domain.TaskID
			for _, task := range result.Updated {
				ids = append(ids, task.ID)
			}
			assert.ElementsMatch(t, []domain.TaskID{toChange.ID, toClear.ID, toGain.ID}, ids)
		}},
		{Name: "a checklist under a new task is its description, not a task", Check: func(t *testing.T) {
			require.Len(t, result.Added, 2)
			assert.Equal(t, "brand new", result.Added[0].Text)
			assert.Equal(t, "new task body\n- [ ] not a task", result.Added[0].Description)
			assert.Equal(t, "also new", result.Added[1].Text)
			assert.Empty(t, result.Added[1].Description)
		}},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), tc.Check)
	}
}

func TestEditUsecase_Edit_DescriptionChangedMeanwhile(t *testing.T) {
	ctx := context.Background()
	f := newEditFixture(t)
	task, err := f.s.Tasks.Add(ctx, usecase.AddInput{
		Dir: f.repo, Text: "title", Description: "- [ ] step", Target: usecase.AddTarget_Default,
		Actor: domain.Actor_Human, Now: f.clock.Now(),
	})
	require.NoError(t, err)

	_, err = f.edit(t, usecase.EditInput{}, func(doc string) string {
		// An agent ticks the checklist while the person rewords the title.
		agentBody := "- [x] step"
		_, err := f.s.Tasks.Update(ctx, usecase.UpdateInput{
			Task: usecase.TaskRefs{Refs: []string{string(task.ID)}, Scope: usecase.ListScope_Everywhere}, Description: &agentBody,
		})
		require.NoError(t, err)
		return strings.Replace(doc, "] title <!--", "] new title <!--", 1)
	})
	require.NoError(t, err)

	got := f.get(t, task.ID)
	assert.Equal(t, "new title", got.Text)
	assert.Equal(t, "- [x] step", got.Description, "the untouched description keeps the agent's change")
}

func TestEditUsecase_EditTask(t *testing.T) {
	ctx := context.Background()
	refs := func(task domain.Task) usecase.TaskRefs {
		return usecase.TaskRefs{Refs: []string{string(task.ID)}, Scope: usecase.ListScope_Everywhere}
	}
	newTask := func(t *testing.T, f *editFixture, description string) domain.Task {
		t.Helper()
		task, err := f.s.Tasks.Add(ctx, usecase.AddInput{
			Dir: f.repo, Text: "title", Description: description, Target: usecase.AddTarget_Default,
			Actor: domain.Actor_Human, Now: f.clock.Now(),
		})
		require.NoError(t, err)
		return task
	}

	t.Run("the document is the title, a blank line and the description", func(t *testing.T) {
		f := newEditFixture(t)
		task := newTask(t, f, "- [ ] step")
		var seen string
		f.editor.Fn = func(doc string) string { seen = doc; return doc }
		result, err := f.s.Edit.EditTask(ctx, refs(task))
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(seen, "title\n\n- [ ] step\n\n<!--"), seen)
		assert.False(t, result.Changed, "an untouched document changes nothing")
		assert.Equal(t, task, result.Task)
		_, err = os.Stat(f.editor.Paths[0])
		assert.ErrorIs(t, err, os.ErrNotExist, "the document is removed")
	})

	testCases := []struct {
		Name                string
		Description         string
		Change              func(doc string) string
		ExpectedTitle       string
		ExpectedDescription string
		ExpectedChanged     bool
	}{
		{Name: "title", Description: "body",
			Change:        func(doc string) string { return strings.Replace(doc, "title\n", "new title\n", 1) },
			ExpectedTitle: "new title", ExpectedDescription: "body", ExpectedChanged: true},
		{Name: "description", Description: "body",
			Change:        func(doc string) string { return strings.Replace(doc, "body\n", "- [x] new body\n  - [ ] nested\n", 1) },
			ExpectedTitle: "title", ExpectedDescription: "- [x] new body\n  - [ ] nested", ExpectedChanged: true},
		{Name: "description cleared", Description: "body",
			Change:        func(doc string) string { return strings.Replace(doc, "body\n", "", 1) },
			ExpectedTitle: "title", ExpectedDescription: "", ExpectedChanged: true},
		{Name: "description added", Description: "",
			Change:        func(doc string) string { return strings.Replace(doc, "title\n\n", "title\n\nfresh\n\nsecond\n", 1) },
			ExpectedTitle: "title", ExpectedDescription: "fresh\n\nsecond", ExpectedChanged: true},
		{Name: "comments are ignored, also inside the description", Description: "a\nb",
			Change: func(doc string) string {
				return "<!-- note -->\n" + strings.Replace(doc, "a\nb\n", "a\n<!-- between -->\nb <!-- inline -->\n", 1)
			},
			ExpectedTitle: "title", ExpectedDescription: "a\nb", ExpectedChanged: false},
		{Name: "help removed", Description: "body",
			Change:        func(doc string) string { return doc[:strings.Index(doc, "<!--")] },
			ExpectedTitle: "title", ExpectedDescription: "body", ExpectedChanged: false},
		{Name: "spaces around the title", Description: "body",
			Change:        func(doc string) string { return "  " + strings.Replace(doc, "title\n", "title  \n", 1) },
			ExpectedTitle: "title", ExpectedDescription: "body", ExpectedChanged: false},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			f := newEditFixture(t)
			task := newTask(t, f, tc.Description)
			f.editor.Fn = tc.Change
			result, err := f.s.Edit.EditTask(ctx, refs(task))
			require.NoError(t, err)
			assert.Equal(t, tc.ExpectedChanged, result.Changed)
			got := f.get(t, task.ID)
			assert.Equal(t, got, result.Task)
			assert.Equal(t, tc.ExpectedTitle, got.Text)
			assert.Equal(t, tc.ExpectedDescription, got.Description)
		})
	}

	formatCases := []struct {
		Name   string
		Change func(doc string) string
		Reason string
	}{
		{Name: "empty title", Change: func(doc string) string { return strings.Replace(doc, "title\n", "\n", 1) }, Reason: "line 1: the title is empty"},
		{Name: "blank first line", Change: func(doc string) string { return "\n" + doc }, Reason: "line 1: the title is empty"},
		{Name: "nothing left", Change: func(string) string { return "<!-- only a comment -->\n" }, Reason: "the title is empty"},
		{Name: "two-line title", Change: func(doc string) string { return strings.Replace(doc, "title\n\n", "title\nmore title\n\n", 1) },
			Reason: "line 2: the title must be one line"},
		{Name: "unclosed comment", Change: func(doc string) string { return doc + "<!-- oops\n" }, Reason: "is never closed"},
	}
	for i, tc := range formatCases {
		t.Run(fmt.Sprintf("FORMAT CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			f := newEditFixture(t)
			task := newTask(t, f, "body")
			var edited string
			f.editor.Fn = func(doc string) string {
				// Also change the description: it must not be applied either.
				edited = tc.Change(strings.Replace(doc, "body\n", "changed\n", 1))
				return edited
			}
			_, err := f.s.Edit.EditTask(ctx, refs(task))
			var formatErr *domain.EditFormatError
			require.ErrorAs(t, err, &formatErr)
			assert.Contains(t, err.Error(), tc.Reason)
			kept, readErr := os.ReadFile(formatErr.KeptPath)
			require.NoError(t, readErr)
			assert.Equal(t, edited, string(kept), "the person's edits are kept")
			assert.Equal(t, task, f.get(t, task.ID), "nothing is applied")
		})
	}

	t.Run("an agent's description change while the editor is open survives", func(t *testing.T) {
		f := newEditFixture(t)
		task := newTask(t, f, "- [ ] step")
		f.editor.Fn = func(doc string) string {
			ticked := "- [x] step"
			_, err := f.s.Tasks.Update(ctx, usecase.UpdateInput{Task: refs(task), Description: &ticked})
			require.NoError(t, err)
			return strings.Replace(doc, "title\n", "new title\n", 1)
		}
		result, err := f.s.Edit.EditTask(ctx, refs(task))
		require.NoError(t, err)
		assert.True(t, result.Changed)
		got := f.get(t, task.ID)
		assert.Equal(t, "new title", got.Text)
		assert.Equal(t, "- [x] step", got.Description)
		assert.Equal(t, got, result.Task)
	})

	t.Run("a task deleted while the editor is open", func(t *testing.T) {
		f := newEditFixture(t)
		task := newTask(t, f, "")
		f.editor.Fn = func(doc string) string {
			_, err := f.s.Tasks.Remove(ctx, refs(task))
			require.NoError(t, err)
			return strings.Replace(doc, "title\n", "new title\n", 1)
		}
		_, err := f.s.Edit.EditTask(ctx, refs(task))
		assert.ErrorIs(t, err, domain.ErrTaskNotFound)
		assert.Contains(t, err.Error(), "your edits are kept in ")
	})

	t.Run("reach", func(t *testing.T) {
		f := newEditFixture(t)
		inProject := newTask(t, f, "")
		inbox := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Inbox, "inbox")
		f.editor.Fn = func(doc string) string { return doc }
		cases := []struct {
			Name string
			Refs usecase.TaskRefs
			Want domain.TaskID
			Err  error
		}{
			{Name: "number on the list", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{strconv.Itoa(int(inProject.ShortID))}}, Want: inProject.ID},
			{Name: "inbox number from the repository", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{strconv.Itoa(int(inbox.ShortID))}}, Err: domain.ErrTaskNotFound},
			{Name: "inbox number with -i", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{strconv.Itoa(int(inbox.ShortID))}, Scope: usecase.ListScope_Inbox}, Want: inbox.ID},
			{Name: "uuid reaches any list", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{string(inbox.ID)}}, Want: inbox.ID},
			{Name: "-i refuses a project task", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{string(inProject.ID)}, Scope: usecase.ListScope_Inbox}, Err: domain.ErrTaskNotFound},
			{Name: "two tasks", Refs: usecase.TaskRefs{Dir: f.repo, Refs: []string{string(inProject.ID), string(inbox.ID)}}, Err: domain.ErrInvalidInput},
		}
		for i, tc := range cases {
			t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
				result, err := f.s.Edit.EditTask(ctx, tc.Refs)
				if tc.Err != nil {
					assert.ErrorIs(t, err, tc.Err)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tc.Want, result.Task.ID)
			})
		}
	})
}

func TestEditUsecase_Edit_InProgress(t *testing.T) {
	ctx := context.Background()
	byID := func(task domain.Task) usecase.TaskRefs {
		return usecase.TaskRefs{Refs: []string{string(task.ID)}, Scope: usecase.ListScope_Everywhere}
	}
	setBox := func(t *testing.T, doc, text, box string) string {
		t.Helper()
		line := lineOf(t, doc, text)
		return strings.Replace(doc, line, "- ["+box+"]"+line[len("- [ ]"):], 1)
	}

	t.Run("an in-progress task is rendered with [/]", func(t *testing.T) {
		f := newEditFixture(t)
		task := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "working")
		_, err := f.s.Tasks.Start(ctx, byID(task), domain.Actor_Agent, f.clock.Now())
		require.NoError(t, err)
		var seen string
		result, err := f.edit(t, usecase.EditInput{}, func(doc string) string { seen = doc; return doc })
		require.NoError(t, err)
		assert.Contains(t, seen, "- [/] working <!--")
		assert.Contains(t, seen, `"- [/] text" is in progress`, "the help explains [/]")
		assert.True(t, result.IsEmpty())
		assert.Equal(t, domain.Actor_Agent, f.get(t, task.ID).StartedBy)
	})

	testCases := []struct {
		Name      string
		From      domain.TaskStatus
		Box       string
		Expected  domain.TaskStatus
		StartedBy domain.Actor // expected; empty when not started
	}{
		{Name: "[ ] to [/] starts it", From: domain.TaskStatus_Pending, Box: "/", Expected: domain.TaskStatus_InProgress, StartedBy: domain.Actor_Human},
		{Name: "[/] to [ ] stops it", From: domain.TaskStatus_InProgress, Box: " ", Expected: domain.TaskStatus_Pending},
		{Name: "[/] to [x] completes it, keeping who started it", From: domain.TaskStatus_InProgress, Box: "x", Expected: domain.TaskStatus_Done, StartedBy: domain.Actor_Agent},
		{Name: "[x] to [ ] reopens it, not started", From: domain.TaskStatus_Done, Box: " ", Expected: domain.TaskStatus_Pending},
		{Name: "[x] to [/] reopens and starts it", From: domain.TaskStatus_Done, Box: "/", Expected: domain.TaskStatus_InProgress, StartedBy: domain.Actor_Human},
		{Name: "[ ] to [x] completes it", From: domain.TaskStatus_Pending, Box: "x", Expected: domain.TaskStatus_Done},
	}
	for i, tc := range testCases {
		t.Run(fmt.Sprintf("CASE %d: %s", i+1, tc.Name), func(t *testing.T) {
			f := newEditFixture(t)
			task := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "task")
			switch tc.From {
			case domain.TaskStatus_Pending:
			case domain.TaskStatus_InProgress:
				_, err := f.s.Tasks.Start(ctx, byID(task), domain.Actor_Agent, f.clock.Now())
				require.NoError(t, err)
			case domain.TaskStatus_Done:
				_, err := f.s.Tasks.Start(ctx, byID(task), domain.Actor_Agent, f.clock.Now())
				require.NoError(t, err)
				_, err = f.s.Tasks.Done(ctx, byID(task), f.clock.Now())
				require.NoError(t, err)
			}
			result, err := f.edit(t, usecase.EditInput{IncludeDone: true}, func(doc string) string {
				return setBox(t, doc, "task", tc.Box)
			})
			require.NoError(t, err)
			require.Len(t, result.Updated, 1)
			got := f.get(t, task.ID)
			assert.Equal(t, tc.Expected, got.Status())
			assert.Equal(t, tc.StartedBy, got.StartedBy)
			assert.Equal(t, tc.StartedBy == "", got.StartedAt.IsZero())
		})
	}

	t.Run("a new [/] line is a task in progress", func(t *testing.T) {
		f := newEditFixture(t)
		result, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
			return strings.Replace(doc, "## shared\n", "## shared\n- [/] doing now\n", 1)
		})
		require.NoError(t, err)
		require.Len(t, result.Added, 1)
		added := f.get(t, result.Added[0].ID)
		assert.Equal(t, domain.TaskStatus_InProgress, added.Status())
		assert.Equal(t, domain.Actor_Human, added.StartedBy)
		assert.NotZero(t, added.ShortID)
	})

	t.Run("an agent starts a task while the editor is open", func(t *testing.T) {
		f := newEditFixture(t)
		untouched := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "agent starts me")
		reworded := add(t, f.s, f.clock, f.repo, usecase.AddTarget_Default, "agent starts me too")
		_, err := f.edit(t, usecase.EditInput{}, func(doc string) string {
			_, err := f.s.Tasks.Start(ctx, usecase.TaskRefs{
				Refs: []string{string(untouched.ID), string(reworded.ID)}, Scope: usecase.ListScope_Everywhere,
			}, domain.Actor_Agent, f.clock.Now())
			require.NoError(t, err)
			// The person still sees "[ ]" and only rewords the second task.
			return strings.Replace(doc, "] agent starts me too <!--", "] reworded <!--", 1)
		})
		require.NoError(t, err)
		for _, task := range []domain.Task{untouched, reworded} {
			got := f.get(t, task.ID)
			assert.Equal(t, domain.TaskStatus_InProgress, got.Status(), got.Text)
			assert.Equal(t, domain.Actor_Agent, got.StartedBy, got.Text)
		}
		assert.Equal(t, "reworded", f.get(t, reworded.ID).Text)
	})
}
