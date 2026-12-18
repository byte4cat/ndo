package usecase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
)

// EditScope is which list `ndo edit` opens.
type EditScope int

const (
	// EditScope_Current is the current project, or the inbox outside a repository.
	EditScope_Current EditScope = iota
	// EditScope_Inbox is the personal inbox.
	EditScope_Inbox
)

// EditInput describes what `ndo edit` opens.
type EditInput struct {
	Dir         string
	Scope       EditScope
	AllBranches bool
	IncludeDone bool
	Actor       domain.Actor // creator of added tasks
	Now         time.Time
}

// EditResult is what an edit changed.
type EditResult struct {
	Added   []domain.Task
	Updated []domain.Task
	Removed []domain.Task
	// Skipped are tasks the person changed that someone else deleted while
	// the editor was open.
	Skipped []domain.Task
}

// IsEmpty reports whether nothing was changed.
func (r EditResult) IsEmpty() bool {
	return len(r.Added)+len(r.Updated)+len(r.Removed)+len(r.Skipped) == 0
}

// EditUsecase lets a person edit a list as a Markdown document.
type EditUsecase struct {
	tx      domain.Transactor
	tasks   domain.TaskRepository
	editor  domain.Editor
	tempDir string
	locator locator
}

// NewEditUsecase returns an EditUsecase that writes its documents to tempDir.
func NewEditUsecase(
	tx domain.Transactor,
	tasks domain.TaskRepository,
	projects domain.ProjectRepository,
	git domain.Git,
	editor domain.Editor,
	tempDir string,
) *EditUsecase {
	return &EditUsecase{
		tx:      tx,
		tasks:   tasks,
		editor:  editor,
		tempDir: tempDir,
		locator: locator{git: git, projects: projects},
	}
}

// editTarget is the list being edited.
type editTarget struct {
	checkout domain.Checkout
	project  domain.Project // empty ID when the inbox or not created yet
	kind     docKind
}

// Edit opens the list in the editor and applies the person's changes. Only
// fields the person changed are written, so changes others make meanwhile
// survive. A malformed document changes nothing and is kept on disk.
func (u *EditUsecase) Edit(ctx context.Context, in EditInput) (EditResult, error) {
	target, err := u.target(ctx, in)
	if err != nil {
		return EditResult{}, err
	}
	original, err := u.load(ctx, target, in)
	if err != nil {
		return EditResult{}, err
	}

	layout := docLayout{Kind: target.kind, Title: "inbox"}
	if target.kind == docKind_Project {
		layout.Title = target.project.Name()
		layout.Branches = docBranches(target.checkout.Branch, original)
	}
	rendered, err := renderDocument(layout, original)
	if err != nil {
		return EditResult{}, err
	}

	path, err := u.writeTemp(rendered)
	if err != nil {
		return EditResult{}, err
	}
	if err := u.editor.Edit(ctx, path); err != nil {
		return EditResult{}, fmt.Errorf("run editor: %w (the document is in %s)", err, path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return EditResult{}, fmt.Errorf("read edited file %s: %w", path, err)
	}

	known := map[domain.TaskID]bool{}
	for _, t := range original {
		known[t.ID] = true
	}
	items, err := parseDocument(string(content), target.kind, known)
	if err != nil {
		var le *lineError
		if errors.As(err, &le) {
			return EditResult{}, &domain.EditFormatError{Line: le.line, Reason: le.reason, KeptPath: path}
		}
		return EditResult{}, err
	}

	result, err := u.apply(ctx, target, in, original, items)
	if err != nil {
		return EditResult{}, fmt.Errorf("%w (your edits are kept in %s)", err, path)
	}
	if err := os.Remove(path); err != nil {
		return EditResult{}, fmt.Errorf("remove edited file %s: %w", path, err)
	}
	return result, nil
}

// EditTaskResult is what editing one task did.
type EditTaskResult struct {
	// Task is the task as it is now; as it was when nothing changed.
	Task    domain.Task
	Changed bool
}

// EditTask opens the one task in names in the editor: its title, then its
// description. Only the fields the person changed are written, so changes
// others make meanwhile survive. A malformed document changes nothing and is
// kept on disk.
func (u *EditUsecase) EditTask(ctx context.Context, in TaskRefs) (EditTaskResult, error) {
	original, err := resolveOne(ctx, u.locator, u.tasks, in)
	if err != nil {
		return EditTaskResult{}, err
	}
	path, err := u.writeTemp(renderTaskDocument(original))
	if err != nil {
		return EditTaskResult{}, err
	}
	if err := u.editor.Edit(ctx, path); err != nil {
		return EditTaskResult{}, fmt.Errorf("run editor: %w (the document is in %s)", err, path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return EditTaskResult{}, fmt.Errorf("read edited file %s: %w", path, err)
	}
	title, description, err := parseTaskDocument(string(content))
	if err != nil {
		var le *lineError
		if errors.As(err, &le) {
			return EditTaskResult{}, &domain.EditFormatError{Line: le.line, Reason: le.reason, KeptPath: path}
		}
		return EditTaskResult{}, err
	}

	result := EditTaskResult{Task: original}
	titleChanged := title != original.Text
	descriptionChanged := description != original.Description
	if titleChanged || descriptionChanged {
		err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
			current, err := u.tasks.Get(ctx, original.ID)
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: task %s was deleted while you were editing it", domain.ErrTaskNotFound, original.ID)
			}
			if err != nil {
				return err
			}
			changed := current
			if titleChanged {
				changed.Text = title
			}
			if descriptionChanged {
				changed.Description = description
			}
			result.Task = changed
			if changed == current {
				return nil
			}
			result.Changed = true
			return u.tasks.Update(ctx, changed)
		})
		if err != nil {
			return EditTaskResult{}, fmt.Errorf("%w (your edits are kept in %s)", err, path)
		}
	}
	if err := os.Remove(path); err != nil {
		return EditTaskResult{}, fmt.Errorf("remove edited file %s: %w", path, err)
	}
	return result, nil
}

func (u *EditUsecase) target(ctx context.Context, in EditInput) (editTarget, error) {
	switch in.Scope {
	case EditScope_Current:
	case EditScope_Inbox:
		return editTarget{kind: docKind_Inbox}, nil
	default:
		return editTarget{}, fmt.Errorf("unknown edit scope %d", in.Scope)
	}
	checkout, inRepo, err := u.locator.inspect(ctx, in.Dir)
	if err != nil {
		return editTarget{}, err
	}
	if !inRepo {
		return editTarget{kind: docKind_Inbox}, nil
	}
	project, err := u.locator.find(ctx, checkout)
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrNotFound):
		project = unsavedProject(checkout)
	default:
		// Includes ErrNoCommits: tasks could not be added to this project.
		return editTarget{}, err
	}
	return editTarget{checkout: checkout, project: project, kind: docKind_Project}, nil
}

func (u *EditUsecase) load(ctx context.Context, target editTarget, in EditInput) ([]domain.Task, error) {
	if target.kind == docKind_Inbox {
		return u.tasks.List(ctx, domain.TaskQuery{
			ProjectID: domain.ProjectID_Inbox, AllBranches: true, IncludeDone: in.IncludeDone,
		})
	}
	if target.project.ID == domain.ProjectID_Inbox {
		return nil, nil
	}
	return u.tasks.List(ctx, domain.TaskQuery{
		ProjectID:   target.project.ID,
		AllBranches: in.AllBranches,
		Branch:      target.checkout.Branch,
		IncludeDone: in.IncludeDone,
	})
}

func (u *EditUsecase) writeTemp(content string) (string, error) {
	f, err := os.CreateTemp(u.tempDir, "ndo-edit-*.md")
	if err != nil {
		return "", fmt.Errorf("create file to edit: %w", err)
	}
	path := f.Name()
	if _, err := f.WriteString(content); err != nil {
		closeQuietly(f)
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// closeQuietly closes a file on a path that already returns another error.
func closeQuietly(f *os.File) {
	_ = f.Close()
}

func (u *EditUsecase) apply(
	ctx context.Context,
	target editTarget,
	in EditInput,
	original []domain.Task,
	items []docItem,
) (EditResult, error) {
	edited := map[domain.TaskID]docItem{}
	var added []docItem
	for _, item := range items {
		if item.ID == "" {
			added = append(added, item)
		} else {
			edited[item.ID] = item
		}
	}

	var result EditResult
	err := u.tx.WithinTx(ctx, func(ctx context.Context) error {
		for _, orig := range original {
			item, kept := edited[orig.ID]
			if !kept {
				if err := u.remove(ctx, orig, &result); err != nil {
					return err
				}
				continue
			}
			if err := u.update(ctx, orig, item, in.Actor, in.Now, &result); err != nil {
				return err
			}
		}
		if len(added) == 0 {
			return nil
		}
		projectID := domain.ProjectID_Inbox
		if target.kind == docKind_Project {
			project, err := u.locator.findOrCreate(ctx, target.checkout, in.Now)
			if err != nil {
				return err
			}
			projectID = project.ID
		}
		for i, item := range added {
			// One nanosecond apart, so that tasks keep the order of the lines.
			createdAt := in.Now.Add(time.Duration(i))
			task, err := u.create(ctx, projectID, item, in.Actor, createdAt)
			if err != nil {
				return err
			}
			result.Added = append(result.Added, task)
		}
		return nil
	})
	return result, err
}

func (u *EditUsecase) remove(ctx context.Context, orig domain.Task, result *EditResult) error {
	err := u.tasks.Delete(ctx, orig.ID)
	if errors.Is(err, domain.ErrNotFound) {
		result.Skipped = append(result.Skipped, orig)
		return nil
	}
	if err != nil {
		return err
	}
	result.Removed = append(result.Removed, orig)
	return nil
}

// update writes the fields the person changed onto the task as it is now.
// A changed box moves the task like start, stop, done and undo, by actor.
func (u *EditUsecase) update(
	ctx context.Context,
	orig domain.Task,
	item docItem,
	actor domain.Actor,
	now time.Time,
	result *EditResult,
) error {
	textChanged := item.Text != orig.Text
	statusChanged := item.Status != orig.Status()
	branchChanged := item.Branch != orig.Branch
	descriptionChanged := item.Description != orig.Description
	if !textChanged && !statusChanged && !branchChanged && !descriptionChanged {
		return nil
	}
	current, err := u.tasks.Get(ctx, orig.ID)
	if errors.Is(err, domain.ErrNotFound) {
		result.Skipped = append(result.Skipped, orig)
		return nil
	}
	if err != nil {
		return err
	}
	changed := current
	if textChanged {
		changed.Text = item.Text
	}
	if branchChanged {
		changed.Branch = item.Branch
	}
	if descriptionChanged {
		changed.Description = item.Description
	}
	if statusChanged {
		if changed, err = moveTo(ctx, u.tasks, changed, item.Status, actor, now); err != nil {
			return err
		}
	}
	if changed == current {
		return nil
	}
	if err := u.tasks.Update(ctx, changed); err != nil {
		return err
	}
	result.Updated = append(result.Updated, changed)
	return nil
}

func (u *EditUsecase) create(
	ctx context.Context,
	projectID domain.ProjectID,
	item docItem,
	actor domain.Actor,
	createdAt time.Time,
) (domain.Task, error) {
	id, err := domain.NewTaskID()
	if err != nil {
		return domain.Task{}, err
	}
	task := domain.Task{
		ID:          id,
		ProjectID:   projectID,
		Branch:      item.Branch,
		Text:        item.Text,
		Description: item.Description,
		Actor:       actor,
		CreatedAt:   createdAt,
	}
	switch item.Status {
	case domain.TaskStatus_Done:
		task.DoneAt = createdAt
	case domain.TaskStatus_InProgress:
		task.StartedAt, task.StartedBy = createdAt, actor
	case domain.TaskStatus_Pending:
	default:
		return domain.Task{}, fmt.Errorf("unknown task status %q", item.Status)
	}
	if !task.IsDone() {
		shortID, err := nextShortID(ctx, u.tasks)
		if err != nil {
			return domain.Task{}, err
		}
		task.ShortID = shortID
	}
	if err := u.tasks.Create(ctx, task); err != nil {
		return domain.Task{}, err
	}
	return task, nil
}
