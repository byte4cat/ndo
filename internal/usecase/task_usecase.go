package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
)

// AddTarget is the list a new task goes to.
type AddTarget int

const (
	// AddTarget_Default is the current project, shared by all branches, or
	// the inbox outside a repository.
	AddTarget_Default AddTarget = iota
	// AddTarget_Branch is the current project, only on the current branch.
	AddTarget_Branch
	// AddTarget_Inbox is the personal inbox.
	AddTarget_Inbox
)

// ListScope is which lists a listing covers.
type ListScope int

const (
	// ListScope_Current is the current project, or the inbox outside a repository.
	ListScope_Current ListScope = iota
	// ListScope_Inbox is the personal inbox.
	ListScope_Inbox
	// ListScope_Everywhere is every project and the inbox.
	ListScope_Everywhere
)

// AddInput describes a task to add.
type AddInput struct {
	Dir         string
	Text        string
	Description string // optional
	Target      AddTarget
	Actor       domain.Actor
	Now         time.Time
}

// CandidateStatus is which tasks a command offers for completion.
type CandidateStatus int

const (
	// CandidateStatus_Any offers every task (show, update, edit, remove).
	CandidateStatus_Any CandidateStatus = iota
	// CandidateStatus_Open offers pending and in-progress tasks (done).
	CandidateStatus_Open
	// CandidateStatus_Pending offers tasks nobody started (start).
	CandidateStatus_Pending
	// CandidateStatus_InProgress offers started tasks (stop).
	CandidateStatus_InProgress
	// CandidateStatus_Done offers completed tasks that still have their number (undo).
	CandidateStatus_Done
)

// CandidatesInput asks which task numbers to offer when completing a command.
type CandidatesInput struct {
	// Tasks is the reach of the command; Refs are the references already
	// typed, which are not offered again.
	Tasks  TaskRefs
	Status CandidateStatus
}

// UpdateInput changes the title or description of one task. A nil field is
// left as it is; an empty Description removes it.
type UpdateInput struct {
	Task        TaskRefs // exactly one reference
	Title       *string
	Description *string
}

// ListInput describes a listing.
type ListInput struct {
	Dir         string
	Scope       ListScope
	AllBranches bool
	IncludeDone bool
}

// TaskGroup is the tasks of one list.
type TaskGroup struct {
	IsInbox bool
	Project domain.Project // when !IsInbox; ID is empty if not created yet
	Tasks   []domain.Task
}

// ListPlace is where a listing's tasks come from. The values are part of
// the JSON output (`scope`), so they are only ever added.
type ListPlace string

const (
	// ListPlace_Project is the current repository's project.
	ListPlace_Project ListPlace = "project"
	// ListPlace_Untracked is a repository that has no project yet: nothing
	// was added to it, or it has no commits.
	ListPlace_Untracked ListPlace = "untracked"
	// ListPlace_Inbox is the personal inbox, asked for or outside a repository.
	ListPlace_Inbox ListPlace = "inbox"
	// ListPlace_Everywhere is every project and the inbox.
	ListPlace_Everywhere ListPlace = "everywhere"
)

// ListResult is a listing.
type ListResult struct {
	Place ListPlace
	// CurrentProject is the project listed for ListPlace_Project; empty ID
	// otherwise.
	CurrentProject domain.Project
	// CurrentBranch is the checked-out branch for ListPlace_Project and
	// ListPlace_Untracked; Branch_Shared when detached or not in a repository.
	CurrentBranch domain.Branch
	Groups        []TaskGroup
	// StaleBranches are branches of the current project that have pending
	// tasks but no longer exist in the repository.
	StaleBranches []domain.Branch
}

// TaskUsecase adds, lists and changes tasks.
type TaskUsecase struct {
	tx      domain.Transactor
	tasks   domain.TaskRepository
	git     domain.Git
	locator locator
}

// NewTaskUsecase returns a TaskUsecase.
func NewTaskUsecase(
	tx domain.Transactor,
	tasks domain.TaskRepository,
	projects domain.ProjectRepository,
	git domain.Git,
) *TaskUsecase {
	return &TaskUsecase{
		tx:      tx,
		tasks:   tasks,
		git:     git,
		locator: locator{git: git, projects: projects},
	}
}

// Add creates a pending task and gives it the next task number.
func (u *TaskUsecase) Add(ctx context.Context, in AddInput) (domain.Task, error) {
	text, err := normalizeTitle(in.Text)
	if err != nil {
		return domain.Task{}, err
	}
	id, err := domain.NewTaskID()
	if err != nil {
		return domain.Task{}, err
	}
	task := domain.Task{
		ID:          id,
		Text:        text,
		Description: domain.NormalizeDescription(in.Description),
		Actor:       in.Actor,
		CreatedAt:   in.Now,
	}

	var checkout domain.Checkout
	inRepo := false
	if in.Target != AddTarget_Inbox {
		if checkout, inRepo, err = u.locator.inspect(ctx, in.Dir); err != nil {
			return domain.Task{}, err
		}
	}
	switch in.Target {
	case AddTarget_Inbox, AddTarget_Default:
	case AddTarget_Branch:
		if !inRepo {
			return domain.Task{}, fmt.Errorf("--branch: %s: %w", in.Dir, domain.ErrNotRepository)
		}
		if checkout.IsDetached() {
			return domain.Task{}, fmt.Errorf("--branch: %w; check out a branch or add a shared task", domain.ErrDetachedHead)
		}
		task.Branch = checkout.Branch
	default:
		return domain.Task{}, fmt.Errorf("unknown add target %d", in.Target)
	}

	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		if inRepo {
			project, err := u.locator.findOrCreate(ctx, checkout, in.Now)
			if err != nil {
				return err
			}
			task.ProjectID = project.ID
		}
		shortID, err := nextShortID(ctx, u.tasks)
		if err != nil {
			return err
		}
		task.ShortID = shortID
		return u.tasks.Create(ctx, task)
	})
	if err != nil {
		return domain.Task{}, err
	}
	return task, nil
}

// List returns the tasks in scope without changing task numbers; programs
// call it on every turn, so the numbers people see must not move.
func (u *TaskUsecase) List(ctx context.Context, in ListInput) (ListResult, error) {
	return u.list(ctx, in, func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) })
}

// ListRenumbered numbers the pending tasks 1..n by creation time, as a person
// listing them expects, then returns the tasks in scope.
func (u *TaskUsecase) ListRenumbered(ctx context.Context, in ListInput) (ListResult, error) {
	return u.list(ctx, in, func(ctx context.Context, fn func(context.Context) error) error {
		return u.tx.WithinTx(ctx, func(ctx context.Context) error {
			if err := u.tasks.Renumber(ctx); err != nil {
				return err
			}
			return fn(ctx)
		})
	})
}

func (u *TaskUsecase) list(
	ctx context.Context,
	in ListInput,
	run func(ctx context.Context, fn func(context.Context) error) error,
) (ListResult, error) {
	switch in.Scope {
	case ListScope_Everywhere:
		var result ListResult
		err := run(ctx, func(ctx context.Context) error {
			var err error
			result, err = u.listEverywhere(ctx, in)
			return err
		})
		return result, err
	case ListScope_Inbox:
		return u.listInbox(ctx, in, run)
	case ListScope_Current:
		checkout, inRepo, err := u.locator.inspect(ctx, in.Dir)
		if err != nil {
			return ListResult{}, err
		}
		if !inRepo {
			return u.listInbox(ctx, in, run)
		}
		return u.listCurrent(ctx, in, checkout, run)
	default:
		return ListResult{}, fmt.Errorf("unknown list scope %d", in.Scope)
	}
}

func (u *TaskUsecase) listInbox(
	ctx context.Context,
	in ListInput,
	run func(ctx context.Context, fn func(context.Context) error) error,
) (ListResult, error) {
	var group TaskGroup
	err := run(ctx, func(ctx context.Context) error {
		tasks, err := u.tasks.List(ctx, domain.TaskQuery{
			ProjectID: domain.ProjectID_Inbox, AllBranches: true, IncludeDone: in.IncludeDone,
		})
		group = TaskGroup{IsInbox: true, Tasks: tasks}
		return err
	})
	if err != nil {
		return ListResult{}, err
	}
	return ListResult{Place: ListPlace_Inbox, Groups: []TaskGroup{group}}, nil
}

func (u *TaskUsecase) listCurrent(
	ctx context.Context,
	in ListInput,
	checkout domain.Checkout,
	run func(ctx context.Context, fn func(context.Context) error) error,
) (ListResult, error) {
	project, err := u.currentProject(ctx, checkout)
	if err != nil {
		return ListResult{}, err
	}
	group := TaskGroup{Project: project}
	err = run(ctx, func(ctx context.Context) error {
		if project.ID == domain.ProjectID_Inbox {
			// Not created yet, so it has no tasks.
			return nil
		}
		tasks, err := u.tasks.List(ctx, domain.TaskQuery{
			ProjectID: project.ID, AllBranches: in.AllBranches, Branch: checkout.Branch, IncludeDone: in.IncludeDone,
		})
		group.Tasks = tasks
		return err
	})
	if err != nil {
		return ListResult{}, err
	}
	stale, err := u.staleBranches(ctx, checkout, project.ID)
	if err != nil {
		return ListResult{}, err
	}
	result := ListResult{
		Place:         ListPlace_Untracked,
		CurrentBranch: checkout.Branch,
		Groups:        []TaskGroup{group},
		StaleBranches: stale,
	}
	if project.ID != domain.ProjectID_Inbox {
		result.Place, result.CurrentProject = ListPlace_Project, project
	}
	return result, nil
}

// currentProject returns the checkout's project, or an unsaved one (empty ID)
// when no task has been added to it yet.
func (u *TaskUsecase) currentProject(ctx context.Context, checkout domain.Checkout) (domain.Project, error) {
	project, err := u.locator.find(ctx, checkout)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrNoCommits) {
		return unsavedProject(checkout), nil
	}
	if err != nil {
		return domain.Project{}, err
	}
	if project.Path == checkout.MainPath && project.RemoteURL == checkout.RemoteURL {
		return project, nil
	}
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		project, err = u.locator.refresh(ctx, project, checkout)
		return err
	})
	return project, err
}

func (u *TaskUsecase) listEverywhere(ctx context.Context, in ListInput) (ListResult, error) {
	tasks, err := u.tasks.List(ctx, domain.TaskQuery{AllProjects: true, AllBranches: true, IncludeDone: in.IncludeDone})
	if err != nil {
		return ListResult{}, err
	}
	projects, err := u.locator.projects.List(ctx)
	if err != nil {
		return ListResult{}, err
	}
	byProject := map[domain.ProjectID][]domain.Task{}
	for _, t := range tasks {
		byProject[t.ProjectID] = append(byProject[t.ProjectID], t)
	}
	var groups []TaskGroup
	for _, p := range projects {
		if len(byProject[p.ID]) > 0 {
			groups = append(groups, TaskGroup{Project: p, Tasks: byProject[p.ID]})
		}
	}
	if inbox := byProject[domain.ProjectID_Inbox]; len(inbox) > 0 {
		groups = append(groups, TaskGroup{IsInbox: true, Tasks: inbox})
	}
	return ListResult{Place: ListPlace_Everywhere, Groups: groups}, nil
}

func (u *TaskUsecase) staleBranches(ctx context.Context, checkout domain.Checkout, projectID domain.ProjectID) ([]domain.Branch, error) {
	if projectID == domain.ProjectID_Inbox {
		return nil, nil
	}
	used, err := u.tasks.PendingBranches(ctx, projectID)
	if err != nil || len(used) == 0 {
		return nil, err
	}
	existing, err := u.git.LocalBranches(ctx, checkout.Dir)
	if err != nil {
		return nil, fmt.Errorf("list branches of %s: %w", checkout.Dir, err)
	}
	var stale []domain.Branch
	for _, b := range used {
		if !slices.Contains(existing, b) {
			stale = append(stale, b)
		}
	}
	return stale, nil
}

// Done completes the referenced tasks. They keep their numbers until the
// next listing, so they can still be undone by number.
func (u *TaskUsecase) Done(ctx context.Context, in TaskRefs, now time.Time) ([]domain.Task, error) {
	return u.updateEach(ctx, in, func(_ context.Context, t domain.Task) (domain.Task, error) {
		return complete(t, now), nil
	})
}

// Undo makes the referenced completed tasks pending again, not started.
func (u *TaskUsecase) Undo(ctx context.Context, in TaskRefs) ([]domain.Task, error) {
	return u.updateEach(ctx, in, func(ctx context.Context, t domain.Task) (domain.Task, error) {
		return reopen(ctx, u.tasks, t)
	})
}

// Start marks the referenced tasks in progress, started by actor. Any number
// of tasks may be in progress at once.
func (u *TaskUsecase) Start(ctx context.Context, in TaskRefs, actor domain.Actor, now time.Time) ([]domain.Task, error) {
	return u.updateEach(ctx, in, func(_ context.Context, t domain.Task) (domain.Task, error) {
		return start(t, actor, now)
	})
}

// Stop makes the referenced in-progress tasks pending again.
func (u *TaskUsecase) Stop(ctx context.Context, in TaskRefs) ([]domain.Task, error) {
	return u.updateEach(ctx, in, func(_ context.Context, t domain.Task) (domain.Task, error) {
		return stop(t)
	})
}

// complete marks a pending or in-progress task done; who started it stays
// recorded. A done task is unchanged.
func complete(t domain.Task, now time.Time) domain.Task {
	if !t.IsDone() {
		t.DoneAt = now
	}
	return t
}

// start marks a pending task in progress; one already in progress is
// unchanged, and a done task is an error.
func start(t domain.Task, actor domain.Actor, now time.Time) (domain.Task, error) {
	switch t.Status() {
	case domain.TaskStatus_Pending:
		t.StartedAt, t.StartedBy = now, actor
		return t, nil
	case domain.TaskStatus_InProgress:
		return t, nil
	case domain.TaskStatus_Done:
		return domain.Task{}, doneError(t)
	default:
		return domain.Task{}, fmt.Errorf("task %s: unknown status %q", t.ID, t.Status())
	}
}

// stop makes an in-progress task pending; a pending one is unchanged, and a
// done task is an error.
func stop(t domain.Task) (domain.Task, error) {
	switch t.Status() {
	case domain.TaskStatus_Pending:
		return t, nil
	case domain.TaskStatus_InProgress:
		t.StartedAt, t.StartedBy = time.Time{}, ""
		return t, nil
	case domain.TaskStatus_Done:
		return domain.Task{}, doneError(t)
	default:
		return domain.Task{}, fmt.Errorf("task %s: unknown status %q", t.ID, t.Status())
	}
}

func doneError(t domain.Task) error {
	return fmt.Errorf("%w: task %s is done; undo it first", domain.ErrConflict, t.Label())
}

// moveTo brings a task to status the way the matching commands would:
// done, start, stop, or undo first when it is done. A done task can be moved
// straight to in progress (undo, then start), as in `ndo edit`.
func moveTo(ctx context.Context, tasks domain.TaskRepository, t domain.Task, status domain.TaskStatus, actor domain.Actor, now time.Time) (domain.Task, error) {
	switch status {
	case domain.TaskStatus_Done:
		return complete(t, now), nil
	case domain.TaskStatus_InProgress:
		t, err := reopen(ctx, tasks, t)
		if err != nil {
			return domain.Task{}, err
		}
		return start(t, actor, now)
	case domain.TaskStatus_Pending:
		if t.IsDone() {
			return reopen(ctx, tasks, t)
		}
		return stop(t)
	default:
		return domain.Task{}, fmt.Errorf("task %s: unknown status %q", t.ID, status)
	}
}

// reopen makes a done task pending, not started, giving it a number if it
// lost its own. A task that is not done is unchanged.
func reopen(ctx context.Context, tasks domain.TaskRepository, t domain.Task) (domain.Task, error) {
	if !t.IsDone() {
		return t, nil
	}
	t.DoneAt = time.Time{}
	t.StartedAt, t.StartedBy = time.Time{}, ""
	if t.ShortID == 0 {
		shortID, err := nextShortID(ctx, tasks)
		if err != nil {
			return domain.Task{}, err
		}
		t.ShortID = shortID
	}
	return t, nil
}

// ShowResult is one task and the list it is on.
type ShowResult struct {
	Task domain.Task
	// Project is the task's project; empty ID for an inbox task.
	Project domain.Project
}

// Candidates returns the numbered tasks a command could name by number, in
// list order, for shell completion. It only reads: it neither renumbers nor
// creates a project.
func (u *TaskUsecase) Candidates(ctx context.Context, in CandidatesInput) ([]domain.Task, error) {
	r, err := u.locator.reach(ctx, in.Tasks)
	if err != nil {
		return nil, err
	}
	query, ok, err := r.query()
	if err != nil || !ok {
		return nil, err
	}
	tasks, err := u.tasks.List(ctx, query)
	if err != nil {
		return nil, err
	}
	var candidates []domain.Task
	for _, t := range tasks {
		offered, err := in.Status.offers(t)
		if err != nil {
			return nil, err
		}
		if offered && !typedAlready(t, in.Tasks.Refs) {
			candidates = append(candidates, t)
		}
	}
	return candidates, nil
}

func (s CandidateStatus) offers(t domain.Task) (bool, error) {
	if t.ShortID == 0 {
		return false, nil
	}
	switch s {
	case CandidateStatus_Any:
		return true, nil
	case CandidateStatus_Open:
		return !t.IsDone(), nil
	case CandidateStatus_Pending:
		return t.Status() == domain.TaskStatus_Pending, nil
	case CandidateStatus_InProgress:
		return t.Status() == domain.TaskStatus_InProgress, nil
	case CandidateStatus_Done:
		return t.IsDone(), nil
	default:
		return false, fmt.Errorf("%w: unknown candidate status %d", domain.ErrInvalidInput, s)
	}
}

// typedAlready reports whether one of refs names t, by number or id prefix.
func typedAlready(t domain.Task, refs []string) bool {
	number := strconv.Itoa(int(t.ShortID))
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == number {
			return true
		}
		if prefix, err := domain.NormalizeIDPrefix(ref); err == nil && strings.HasPrefix(string(t.ID), prefix) {
			return true
		}
	}
	return false
}

// Show returns the task in names, which must name exactly one, and its project.
func (u *TaskUsecase) Show(ctx context.Context, in TaskRefs) (ShowResult, error) {
	task, err := resolveOne(ctx, u.locator, u.tasks, in)
	if err != nil {
		return ShowResult{}, err
	}
	result := ShowResult{Task: task}
	if result.Task.ProjectID == domain.ProjectID_Inbox {
		return result, nil
	}
	if result.Project, err = u.locator.projects.Get(ctx, result.Task.ProjectID); err != nil {
		return ShowResult{}, fmt.Errorf("load project of task %s: %w", result.Task.ID, err)
	}
	return result, nil
}

// Update changes the title or the description of one task, whoever created it.
func (u *TaskUsecase) Update(ctx context.Context, in UpdateInput) (domain.Task, error) {
	if in.Title == nil && in.Description == nil {
		return domain.Task{}, fmt.Errorf("%w: nothing to update; give a new title or description", domain.ErrInvalidInput)
	}
	if err := requireOneRef(in.Task); err != nil {
		return domain.Task{}, err
	}
	var title string
	if in.Title != nil {
		var err error
		if title, err = normalizeTitle(*in.Title); err != nil {
			return domain.Task{}, err
		}
	}
	updated, err := u.updateEach(ctx, in.Task, func(_ context.Context, t domain.Task) (domain.Task, error) {
		if in.Title != nil {
			t.Text = title
		}
		if in.Description != nil {
			t.Description = domain.NormalizeDescription(*in.Description)
		}
		return t, nil
	})
	if err != nil {
		return domain.Task{}, err
	}
	return updated[0], nil
}

// BranchCount is a branch of the current project and its pending tasks.
type BranchCount struct {
	Branch  domain.Branch
	Pending int
}

// PendingBranches returns the branches of the project of the checkout in dir
// that have pending branch-only tasks, by name, for shell completion. It only
// reads; outside a repository or without a project it returns none.
func (u *TaskUsecase) PendingBranches(ctx context.Context, dir string) ([]BranchCount, error) {
	checkout, inRepo, err := u.locator.inspect(ctx, dir)
	if err != nil || !inRepo {
		return nil, err
	}
	project, err := u.locator.find(ctx, checkout)
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrNoCommits) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tasks, err := u.tasks.List(ctx, domain.TaskQuery{ProjectID: project.ID, AllBranches: true})
	if err != nil {
		return nil, err
	}
	counts := map[domain.Branch]int{}
	for _, t := range tasks {
		if !t.Branch.IsShared() {
			counts[t.Branch]++
		}
	}
	var branches []BranchCount
	for b, n := range counts {
		branches = append(branches, BranchCount{Branch: b, Pending: n})
	}
	slices.SortFunc(branches, func(x, y BranchCount) int { return strings.Compare(string(x.Branch), string(y.Branch)) })
	return branches, nil
}

func requireOneRef(in TaskRefs) error {
	if len(in.Refs) != 1 {
		return fmt.Errorf("%w: give exactly one task, not %d", domain.ErrInvalidInput, len(in.Refs))
	}
	return nil
}

// Remove deletes the referenced tasks.
func (u *TaskUsecase) Remove(ctx context.Context, in TaskRefs) ([]domain.Task, error) {
	r, err := u.locator.reach(ctx, in)
	if err != nil {
		return nil, err
	}
	var removed []domain.Task
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		found, err := resolveTasks(ctx, u.tasks, in.Refs, r)
		if err != nil {
			return err
		}
		for _, t := range found {
			if err := u.tasks.Delete(ctx, t.ID); err != nil {
				return err
			}
		}
		removed = found
		return nil
	})
	return removed, err
}

func (u *TaskUsecase) updateEach(
	ctx context.Context,
	in TaskRefs,
	change func(context.Context, domain.Task) (domain.Task, error),
) ([]domain.Task, error) {
	r, err := u.locator.reach(ctx, in)
	if err != nil {
		return nil, err
	}
	var updated []domain.Task
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		found, err := resolveTasks(ctx, u.tasks, in.Refs, r)
		if err != nil {
			return err
		}
		// Every task is tried, so all refused ones are reported together;
		// one refusal rolls back the whole transaction.
		var errs []error
		for _, t := range found {
			changed, err := change(ctx, t)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if changed != t {
				if err := u.tasks.Update(ctx, changed); err != nil {
					return err
				}
			}
			updated = append(updated, changed)
		}
		return errors.Join(errs...)
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// ShareBranch makes the current project's tasks on branch visible on every branch.
func (u *TaskUsecase) ShareBranch(ctx context.Context, dir, branch string) ([]domain.Task, error) {
	return u.eachOnBranch(ctx, dir, branch, func(ctx context.Context, t domain.Task) (domain.Task, error) {
		t.Branch = domain.Branch_Shared
		return t, u.tasks.Update(ctx, t)
	})
}

// DropBranch deletes the current project's tasks on branch, done or not.
func (u *TaskUsecase) DropBranch(ctx context.Context, dir, branch string) ([]domain.Task, error) {
	return u.eachOnBranch(ctx, dir, branch, func(ctx context.Context, t domain.Task) (domain.Task, error) {
		return t, u.tasks.Delete(ctx, t.ID)
	})
}

func (u *TaskUsecase) eachOnBranch(
	ctx context.Context,
	dir, branchName string,
	apply func(context.Context, domain.Task) (domain.Task, error),
) ([]domain.Task, error) {
	branch, err := validateBranchName(branchName)
	if err != nil {
		return nil, err
	}
	checkout, err := u.locator.inspectRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	var affected []domain.Task
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		project, err := u.locator.find(ctx, checkout)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		tasks, err := u.tasks.List(ctx, domain.TaskQuery{ProjectID: project.ID, AllBranches: true, IncludeDone: true})
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if t.Branch != branch {
				continue
			}
			changed, err := apply(ctx, t)
			if err != nil {
				return err
			}
			affected = append(affected, changed)
		}
		return nil
	})
	return affected, err
}
