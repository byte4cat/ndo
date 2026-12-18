// Package usecase holds what ndo's commands do, independent of how they are
// invoked.
package usecase

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
)

// locator finds the project of a checkout.
type locator struct {
	git      domain.Git
	projects domain.ProjectRepository
}

// inspect describes dir; ok is false outside a git repository.
func (l locator) inspect(ctx context.Context, dir string) (domain.Checkout, bool, error) {
	checkout, err := l.git.Inspect(ctx, dir)
	if errors.Is(err, domain.ErrNotRepository) {
		return domain.Checkout{}, false, nil
	}
	if err != nil {
		return domain.Checkout{}, false, fmt.Errorf("inspect git checkout %s: %w", dir, err)
	}
	return checkout, true, nil
}

// inspectRepo is inspect for commands that only make sense in a repository.
func (l locator) inspectRepo(ctx context.Context, dir string) (domain.Checkout, error) {
	checkout, ok, err := l.inspect(ctx, dir)
	if err != nil {
		return domain.Checkout{}, err
	}
	if !ok {
		return domain.Checkout{}, fmt.Errorf("%s: %w", dir, domain.ErrNotRepository)
	}
	return checkout, nil
}

// find returns the checkout's project: ErrNotFound when it has not been
// created yet, ErrNoCommits when the repository cannot be identified.
func (l locator) find(ctx context.Context, checkout domain.Checkout) (domain.Project, error) {
	if checkout.LinkedProjectID != domain.ProjectID_Inbox {
		project, err := l.projects.Get(ctx, checkout.LinkedProjectID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Project{}, fmt.Errorf(
				"this checkout is linked (git config ndo.project) to project %s, which is not in the database; "+
					"run `ndo project relink <id>` to link it to an existing project: %w",
				checkout.LinkedProjectID, domain.ErrProjectNotFound)
		}
		return project, err
	}
	if !checkout.HasCommits() {
		return domain.Project{}, noCommitsError(checkout)
	}
	return l.projects.FindByRootCommit(ctx, checkout.RootCommit)
}

// findOrCreate returns the checkout's project, creating it on first use. It
// must run inside a transaction so two processes cannot both create it.
func (l locator) findOrCreate(ctx context.Context, checkout domain.Checkout, now time.Time) (domain.Project, error) {
	project, err := l.find(ctx, checkout)
	if err == nil {
		return l.refresh(ctx, project, checkout)
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.Project{}, err
	}
	id, err := domain.NewProjectID()
	if err != nil {
		return domain.Project{}, err
	}
	project = domain.Project{
		ID:         id,
		RootCommit: checkout.RootCommit,
		RemoteURL:  checkout.RemoteURL,
		Path:       checkout.MainPath,
		CreatedAt:  now,
	}
	if err := l.projects.Create(ctx, project); err != nil {
		return domain.Project{}, err
	}
	return project, nil
}

// refresh records where the project was last seen.
func (l locator) refresh(ctx context.Context, project domain.Project, checkout domain.Checkout) (domain.Project, error) {
	if project.Path == checkout.MainPath && project.RemoteURL == checkout.RemoteURL {
		return project, nil
	}
	project.Path = checkout.MainPath
	project.RemoteURL = checkout.RemoteURL
	if err := l.projects.Update(ctx, project); err != nil {
		return domain.Project{}, err
	}
	return project, nil
}

// unsavedProject describes a checkout whose project does not exist yet.
func unsavedProject(checkout domain.Checkout) domain.Project {
	return domain.Project{RootCommit: checkout.RootCommit, RemoteURL: checkout.RemoteURL, Path: checkout.MainPath}
}

func noCommitsError(checkout domain.Checkout) error {
	return fmt.Errorf("%s: %w: ndo identifies a project by its first commit, so make a commit first "+
		"or use --inbox to add to your personal inbox", checkout.MainPath, domain.ErrNoCommits)
}

// TaskRefs names the tasks done, undo and remove act on. A task number only
// reaches the tasks `ndo list` with the same flags shows, so a number read off
// one list cannot change a task the person cannot see; a UUID reaches any task
// unless Scope is ListScope_Inbox, which refuses everything outside the inbox.
type TaskRefs struct {
	Dir         string
	Refs        []string
	Scope       ListScope
	AllBranches bool
}

// reachKind is how far the task references of one command reach.
type reachKind int

const (
	// reachKind_Everywhere accepts any task (-e).
	reachKind_Everywhere reachKind = iota
	// reachKind_InboxOnly accepts only inbox tasks, by number or UUID (-i).
	reachKind_InboxOnly
	// reachKind_InboxList limits numbers to the inbox (outside a repository).
	reachKind_InboxList
	// reachKind_Project limits numbers to the current project's list.
	reachKind_Project
	// reachKind_Untracked is a repository with no ndo project: no number reaches.
	reachKind_Untracked
)

type reach struct {
	kind        reachKind
	projectID   domain.ProjectID
	branch      domain.Branch
	allBranches bool
}

// check reports a task the reach does not allow; byNumber says whether ref
// named it by its task number.
func (r reach) check(task domain.Task, ref string, byNumber bool) error {
	ref = strings.TrimSpace(ref)
	outside := fmt.Errorf("%w: task %s is not in this list; add -a for every branch, -i for the inbox or -e for everywhere",
		domain.ErrTaskNotFound, ref)
	switch r.kind {
	case reachKind_Everywhere:
		return nil
	case reachKind_InboxOnly:
		if task.ProjectID != domain.ProjectID_Inbox {
			return fmt.Errorf("%w: task %s is not in the inbox", domain.ErrTaskNotFound, ref)
		}
		return nil
	case reachKind_InboxList:
		if byNumber && task.ProjectID != domain.ProjectID_Inbox {
			return outside
		}
		return nil
	case reachKind_Project:
		onList := task.ProjectID == r.projectID &&
			(r.allBranches || task.Branch == domain.Branch_Shared || task.Branch == r.branch)
		if byNumber && !onList {
			return outside
		}
		return nil
	case reachKind_Untracked:
		if byNumber {
			return outside
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown task reach %d", domain.ErrInvalidInput, r.kind)
	}
}

// reach works out which tasks the references of in may name, as `ndo list`
// with the same flags would show them.
func (l locator) reach(ctx context.Context, in TaskRefs) (reach, error) {
	switch in.Scope {
	case ListScope_Everywhere:
		return reach{kind: reachKind_Everywhere}, nil
	case ListScope_Inbox:
		return reach{kind: reachKind_InboxOnly}, nil
	case ListScope_Current:
		checkout, inRepo, err := l.inspect(ctx, in.Dir)
		if err != nil {
			return reach{}, err
		}
		if !inRepo {
			return reach{kind: reachKind_InboxList}, nil
		}
		project, err := l.find(ctx, checkout)
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrNoCommits) {
			return reach{kind: reachKind_Untracked}, nil
		}
		if err != nil {
			return reach{}, err
		}
		return reach{kind: reachKind_Project, projectID: project.ID, branch: checkout.Branch, allBranches: in.AllBranches}, nil
	default:
		return reach{}, fmt.Errorf("%w: unknown list scope %d", domain.ErrInvalidInput, in.Scope)
	}
}

// query selects the tasks whose numbers the reach allows; ok is false when
// it allows no number.
func (r reach) query() (query domain.TaskQuery, ok bool, err error) {
	switch r.kind {
	case reachKind_Everywhere:
		return domain.TaskQuery{AllProjects: true, AllBranches: true, IncludeDone: true}, true, nil
	case reachKind_InboxOnly, reachKind_InboxList:
		return domain.TaskQuery{ProjectID: domain.ProjectID_Inbox, AllBranches: true, IncludeDone: true}, true, nil
	case reachKind_Project:
		return domain.TaskQuery{
			ProjectID: r.projectID, AllBranches: r.allBranches, Branch: r.branch, IncludeDone: true,
		}, true, nil
	case reachKind_Untracked:
		return domain.TaskQuery{}, false, nil
	default:
		return domain.TaskQuery{}, false, fmt.Errorf("%w: unknown task reach %d", domain.ErrInvalidInput, r.kind)
	}
}

// resolveOne finds the one task in names, within its reach.
func resolveOne(ctx context.Context, l locator, tasks domain.TaskRepository, in TaskRefs) (domain.Task, error) {
	if err := requireOneRef(in); err != nil {
		return domain.Task{}, err
	}
	r, err := l.reach(ctx, in)
	if err != nil {
		return domain.Task{}, err
	}
	found, err := resolveTasks(ctx, tasks, in.Refs, r)
	if err != nil {
		return domain.Task{}, err
	}
	return found[0], nil
}

// resolveTasks finds the tasks that refs name. Each ref is a task number or a
// UUID prefix that r allows. If any ref fails, no task is returned.
func resolveTasks(ctx context.Context, tasks domain.TaskRepository, refs []string, r reach) ([]domain.Task, error) {
	if len(refs) == 0 {
		return nil, fmt.Errorf("%w: no task given", domain.ErrInvalidInput)
	}
	var found []domain.Task
	var errs []error
	seen := map[domain.TaskID]bool{}
	for _, ref := range refs {
		task, byNumber, err := resolveTask(ctx, tasks, ref)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := r.check(task, ref, byNumber); err != nil {
			errs = append(errs, err)
			continue
		}
		if !seen[task.ID] {
			seen[task.ID] = true
			found = append(found, task)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return found, nil
}

// resolveTask finds the task ref names; byNumber says it was found by its task number.
func resolveTask(ctx context.Context, tasks domain.TaskRepository, ref string) (task domain.Task, byNumber bool, err error) {
	ref = strings.TrimSpace(ref)
	if n, err := strconv.Atoi(ref); err == nil && n > 0 {
		found, err := tasks.FindByShortID(ctx, domain.ShortID(n))
		if err == nil {
			return found, true, nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return domain.Task{}, false, err
		}
		// A number that long might also be the start of a UUID.
		if len(ref) < domain.MinIDPrefixLen {
			return domain.Task{}, false, fmt.Errorf("%w: no task numbered %d (run `ndo list` to see the numbers)",
				domain.ErrTaskNotFound, n)
		}
	}
	prefix, err := domain.NormalizeIDPrefix(ref)
	if err != nil {
		return domain.Task{}, false, err
	}
	matches, err := tasks.FindByIDPrefix(ctx, prefix)
	if err != nil {
		return domain.Task{}, false, err
	}
	switch len(matches) {
	case 0:
		return domain.Task{}, false, fmt.Errorf("%w: no task number or id starts with %q", domain.ErrTaskNotFound, ref)
	case 1:
		return matches[0], false, nil
	default:
		return domain.Task{}, false, fmt.Errorf("%w: id prefix %q matches %d tasks; give more characters",
			domain.ErrAmbiguousRef, ref, len(matches))
	}
}

// nextShortID returns the number a newly pending task gets.
func nextShortID(ctx context.Context, tasks domain.TaskRepository) (domain.ShortID, error) {
	maxID, err := tasks.MaxShortID(ctx)
	if err != nil {
		return 0, err
	}
	return maxID + 1, nil
}

// normalizeTitle trims a task's title and rejects an empty or multi-line one.
func normalizeTitle(s string) (string, error) {
	title := strings.TrimSpace(s)
	if title == "" {
		return "", fmt.Errorf("%w: the task text is empty", domain.ErrInvalidInput)
	}
	// A title is one line: `ndo edit` writes each task on a single line.
	if strings.ContainsAny(title, "\r\n") {
		return "", fmt.Errorf("%w: the task title must be one line; put the rest in the description (-m)", domain.ErrInvalidInput)
	}
	return title, nil
}

// validateBranchName rejects names that cannot be a git branch.
func validateBranchName(name string) (domain.Branch, error) {
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", fmt.Errorf("%w: %q is not a branch name", domain.ErrInvalidInput, name)
	}
	return domain.Branch(name), nil
}
