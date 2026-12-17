package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
)

// ProjectList is every project and the inbox, with pending counts.
type ProjectList struct {
	Projects     []domain.ProjectSummary
	InboxPending int
}

// RelinkResult is what relink changed.
type RelinkResult struct {
	Project domain.Project
	// Merged is the project the checkout belonged to before, whose tasks
	// were moved and which was deleted; empty ID if there was none.
	Merged     domain.Project
	MovedTasks int
	// LinkedByConfig is true when the checkout was linked through git config
	// (ndo.project) rather than by root commit; nothing is merged then.
	LinkedByConfig bool
}

// ProjectUsecase lists projects and changes which project a checkout belongs to.
type ProjectUsecase struct {
	tx       domain.Transactor
	tasks    domain.TaskRepository
	projects domain.ProjectRepository
	git      domain.Git
	locator  locator
}

// NewProjectUsecase returns a ProjectUsecase.
func NewProjectUsecase(
	tx domain.Transactor,
	tasks domain.TaskRepository,
	projects domain.ProjectRepository,
	git domain.Git,
) *ProjectUsecase {
	return &ProjectUsecase{
		tx:       tx,
		tasks:    tasks,
		projects: projects,
		git:      git,
		locator:  locator{git: git, projects: projects},
	}
}

// List returns every project with its number of pending tasks.
func (u *ProjectUsecase) List(ctx context.Context) (ProjectList, error) {
	projects, err := u.projects.List(ctx)
	if err != nil {
		return ProjectList{}, err
	}
	counts, err := u.tasks.PendingCounts(ctx)
	if err != nil {
		return ProjectList{}, err
	}
	list := ProjectList{InboxPending: counts[domain.ProjectID_Inbox]}
	for _, p := range projects {
		list.Projects = append(list.Projects, domain.ProjectSummary{Project: p, PendingCount: counts[p.ID]})
	}
	return list, nil
}

// Relink makes the checkout in dir belong to the project whose id starts
// with idPrefix.
//
// When the target is identified by its root commit (history was rewritten),
// it takes over the checkout's new root commit, and the project created
// automatically for that new root is merged into it and deleted. Otherwise
// (the target is a split project, or the checkout is already linked by git
// config) the checkout is linked by git config and no project's tasks move:
// the project the checkout used to find may be the real upstream.
func (u *ProjectUsecase) Relink(ctx context.Context, dir, idPrefix string) (RelinkResult, error) {
	prefix, err := domain.NormalizeIDPrefix(idPrefix)
	if err != nil {
		return RelinkResult{}, err
	}
	checkout, err := u.locator.inspectRepo(ctx, dir)
	if err != nil {
		return RelinkResult{}, err
	}

	var result RelinkResult
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		target, err := u.findProject(ctx, prefix)
		if err != nil {
			return err
		}
		current, err := u.locator.find(ctx, checkout)
		switch {
		case err == nil:
			if current.ID == target.ID {
				return fmt.Errorf("%w: this checkout already belongs to project %s", domain.ErrConflict, target.ID)
			}
		case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrNoCommits),
			errors.Is(err, domain.ErrProjectNotFound):
			current = domain.Project{}
		default:
			return err
		}

		result.LinkedByConfig = target.RootCommit == "" || checkout.LinkedProjectID != domain.ProjectID_Inbox ||
			!checkout.HasCommits()
		if !result.LinkedByConfig {
			if current.ID != domain.ProjectID_Inbox {
				moved, err := u.tasks.MoveToProject(ctx, current.ID, target.ID)
				if err != nil {
					return err
				}
				if err := u.projects.Delete(ctx, current.ID); err != nil {
					return err
				}
				result.Merged, result.MovedTasks = current, moved
			}
			target.RootCommit = checkout.RootCommit
		}
		target.Path, target.RemoteURL = checkout.MainPath, checkout.RemoteURL
		if err := u.projects.Update(ctx, target); err != nil {
			return err
		}
		result.Project = target
		return nil
	})
	if err != nil {
		return RelinkResult{}, err
	}
	if result.LinkedByConfig {
		if err := u.git.LinkProject(ctx, dir, result.Project.ID); err != nil {
			return RelinkResult{}, fmt.Errorf("record project %s in git config of %s: %w", result.Project.ID, dir, err)
		}
	}
	return result, nil
}

// Split makes the checkout in dir a new, empty project of its own, for a
// fork that shares its root commit with the upstream repository.
func (u *ProjectUsecase) Split(ctx context.Context, dir string, now time.Time) (domain.Project, error) {
	checkout, err := u.locator.inspectRepo(ctx, dir)
	if err != nil {
		return domain.Project{}, err
	}
	id, err := domain.NewProjectID()
	if err != nil {
		return domain.Project{}, err
	}
	project := domain.Project{
		ID:        id,
		RemoteURL: checkout.RemoteURL,
		Path:      checkout.MainPath,
		CreatedAt: now,
	}
	err = u.tx.WithinTx(ctx, func(ctx context.Context) error {
		current, err := u.locator.find(ctx, checkout)
		if err == nil && current.RootCommit == "" {
			return fmt.Errorf("%w: this checkout is already its own project %s", domain.ErrConflict, current.ID)
		}
		return u.projects.Create(ctx, project)
	})
	if err != nil {
		return domain.Project{}, err
	}
	// The link lives in git config, outside the transaction, so it is written
	// after the project exists.
	if err := u.git.LinkProject(ctx, dir, project.ID); err != nil {
		linkErr := fmt.Errorf("record project %s in git config of %s: %w", project.ID, dir, err)
		if delErr := u.projects.Delete(ctx, project.ID); delErr != nil {
			return domain.Project{}, errors.Join(linkErr, fmt.Errorf("remove unlinked project: %w", delErr))
		}
		return domain.Project{}, linkErr
	}
	return project, nil
}

func (u *ProjectUsecase) findProject(ctx context.Context, prefix string) (domain.Project, error) {
	matches, err := u.projects.FindByIDPrefix(ctx, prefix)
	if err != nil {
		return domain.Project{}, err
	}
	switch len(matches) {
	case 0:
		return domain.Project{}, fmt.Errorf("%w: no project id starts with %q (see `ndo projects`)",
			domain.ErrProjectNotFound, prefix)
	case 1:
		return matches[0], nil
	default:
		return domain.Project{}, fmt.Errorf("%w: id prefix %q matches %d projects; give more characters",
			domain.ErrAmbiguousRef, prefix, len(matches))
	}
}
