package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/byte4cat/ndo/internal/domain"
)

type projectRepository struct {
	db *sql.DB
}

// NewProjectRepository returns the ProjectRepository of the store.
func NewProjectRepository(s *Store) domain.ProjectRepository {
	return &projectRepository{db: s.db}
}

const projectColumns = "id, root_commit, remote_url, path, created_at"

// Create implements domain.ProjectRepository.
func (r *projectRepository) Create(ctx context.Context, project domain.Project) error {
	_, err := conn(ctx, r.db).ExecContext(ctx,
		"INSERT INTO projects (id, root_commit, remote_url, path, created_at) VALUES (?, ?, ?, ?, ?)",
		string(project.ID), nullString(project.RootCommit), project.RemoteURL, project.Path,
		formatTime(project.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert project %s: %w", project.ID, err)
	}
	return nil
}

// Get implements domain.ProjectRepository.
func (r *projectRepository) Get(ctx context.Context, id domain.ProjectID) (domain.Project, error) {
	row := conn(ctx, r.db).QueryRowContext(ctx, "SELECT "+projectColumns+" FROM projects WHERE id = ?", string(id))
	project, err := scanProject(row)
	if err != nil {
		return domain.Project{}, fmt.Errorf("load project %s: %w", id, err)
	}
	return project, nil
}

// FindByRootCommit implements domain.ProjectRepository.
func (r *projectRepository) FindByRootCommit(ctx context.Context, rootCommit string) (domain.Project, error) {
	row := conn(ctx, r.db).QueryRowContext(ctx,
		"SELECT "+projectColumns+" FROM projects WHERE root_commit = ?", rootCommit)
	project, err := scanProject(row)
	if err != nil {
		return domain.Project{}, fmt.Errorf("load project with root commit %s: %w", rootCommit, err)
	}
	return project, nil
}

// FindByIDPrefix implements domain.ProjectRepository.
func (r *projectRepository) FindByIDPrefix(ctx context.Context, prefix string) ([]domain.Project, error) {
	projects, err := r.query(ctx,
		"SELECT "+projectColumns+` FROM projects WHERE id LIKE ? ESCAPE '\' ORDER BY path, id`, escapeLike(prefix)+"%")
	if err != nil {
		return nil, fmt.Errorf("find projects with id prefix %q: %w", prefix, err)
	}
	return projects, nil
}

// List implements domain.ProjectRepository.
func (r *projectRepository) List(ctx context.Context) ([]domain.Project, error) {
	projects, err := r.query(ctx, "SELECT "+projectColumns+" FROM projects ORDER BY path, id")
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	return projects, nil
}

// Update implements domain.ProjectRepository.
func (r *projectRepository) Update(ctx context.Context, project domain.Project) error {
	res, err := conn(ctx, r.db).ExecContext(ctx,
		"UPDATE projects SET root_commit = ?, remote_url = ?, path = ?, created_at = ? WHERE id = ?",
		nullString(project.RootCommit), project.RemoteURL, project.Path,
		formatTime(project.CreatedAt), string(project.ID))
	if err != nil {
		return fmt.Errorf("update project %s: %w", project.ID, err)
	}
	return requireOneRow(res, fmt.Sprintf("update project %s", project.ID))
}

// Delete implements domain.ProjectRepository.
func (r *projectRepository) Delete(ctx context.Context, id domain.ProjectID) error {
	res, err := conn(ctx, r.db).ExecContext(ctx, "DELETE FROM projects WHERE id = ?", string(id))
	if err != nil {
		return fmt.Errorf("delete project %s: %w", id, err)
	}
	return requireOneRow(res, fmt.Sprintf("delete project %s", id))
}

func (r *projectRepository) query(ctx context.Context, stmt string, args ...any) ([]domain.Project, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)
	var projects []domain.Project
	for rows.Next() {
		project, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return projects, nil
}

func scanProject(s scanner) (domain.Project, error) {
	var (
		id, remoteURL, path, createdAt string
		rootCommit                     sql.NullString
	)
	err := s.Scan(&id, &rootCommit, &remoteURL, &path, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Project{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Project{}, err
	}
	created, err := parseTime(createdAt)
	if err != nil {
		return domain.Project{}, fmt.Errorf("project %s: %w", id, err)
	}
	return domain.Project{
		ID:         domain.ProjectID(id),
		RootCommit: rootCommit.String,
		RemoteURL:  remoteURL,
		Path:       path,
		CreatedAt:  created,
	}, nil
}
