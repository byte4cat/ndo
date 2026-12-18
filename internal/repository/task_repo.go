package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/byte4cat/ndo/internal/domain"
)

type taskRepository struct {
	db *sql.DB
}

// NewTaskRepository returns the TaskRepository of the store.
func NewTaskRepository(s *Store) domain.TaskRepository {
	return &taskRepository{db: s.db}
}

const taskColumns = "id, short_id, project_id, branch, text, description, actor, created_at, started_at, started_by, done_at"

// Create implements domain.TaskRepository.
func (r *taskRepository) Create(ctx context.Context, task domain.Task) error {
	_, err := conn(ctx, r.db).ExecContext(ctx,
		"INSERT INTO tasks ("+taskColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		string(task.ID), nullShortID(task.ShortID), nullString(string(task.ProjectID)), nullString(string(task.Branch)),
		task.Text, nullString(task.Description), string(task.Actor), formatTime(task.CreatedAt),
		formatOptionalTime(task.StartedAt), nullString(string(task.StartedBy)), formatOptionalTime(task.DoneAt))
	if err != nil {
		return fmt.Errorf("insert task %s: %w", task.ID, err)
	}
	return nil
}

// Get implements domain.TaskRepository.
func (r *taskRepository) Get(ctx context.Context, id domain.TaskID) (domain.Task, error) {
	row := conn(ctx, r.db).QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", string(id))
	task, err := scanTask(row)
	if err != nil {
		return domain.Task{}, fmt.Errorf("load task %s: %w", id, err)
	}
	return task, nil
}

// FindByShortID implements domain.TaskRepository.
func (r *taskRepository) FindByShortID(ctx context.Context, shortID domain.ShortID) (domain.Task, error) {
	row := conn(ctx, r.db).QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE short_id = ?", int(shortID))
	task, err := scanTask(row)
	if err != nil {
		return domain.Task{}, fmt.Errorf("load task number %d: %w", shortID, err)
	}
	return task, nil
}

// FindByIDPrefix implements domain.TaskRepository.
func (r *taskRepository) FindByIDPrefix(ctx context.Context, prefix string) ([]domain.Task, error) {
	tasks, err := r.query(ctx, "SELECT "+taskColumns+` FROM tasks WHERE id LIKE ? ESCAPE '\' ORDER BY created_at, id`,
		escapeLike(prefix)+"%")
	if err != nil {
		return nil, fmt.Errorf("find tasks with id prefix %q: %w", prefix, err)
	}
	return tasks, nil
}

// List implements domain.TaskRepository.
func (r *taskRepository) List(ctx context.Context, query domain.TaskQuery) ([]domain.Task, error) {
	var where []string
	var args []any
	if !query.AllProjects {
		if query.ProjectID == domain.ProjectID_Inbox {
			where = append(where, "project_id IS NULL")
		} else {
			where = append(where, "project_id = ?")
			args = append(args, string(query.ProjectID))
		}
	}
	if !query.AllBranches {
		where = append(where, "(branch IS NULL OR branch = ?)")
		args = append(args, string(query.Branch))
	}
	if !query.IncludeDone {
		where = append(where, "done_at IS NULL")
	}
	stmt := "SELECT " + taskColumns + " FROM tasks"
	if len(where) > 0 {
		stmt += " WHERE " + strings.Join(where, " AND ")
	}
	stmt += " ORDER BY created_at, id"
	tasks, err := r.query(ctx, stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	return tasks, nil
}

// Update implements domain.TaskRepository.
func (r *taskRepository) Update(ctx context.Context, task domain.Task) error {
	res, err := conn(ctx, r.db).ExecContext(ctx,
		`UPDATE tasks SET short_id = ?, project_id = ?, branch = ?, text = ?, description = ?, actor = ?,
		 created_at = ?, started_at = ?, started_by = ?, done_at = ? WHERE id = ?`,
		nullShortID(task.ShortID), nullString(string(task.ProjectID)), nullString(string(task.Branch)),
		task.Text, nullString(task.Description), string(task.Actor), formatTime(task.CreatedAt),
		formatOptionalTime(task.StartedAt), nullString(string(task.StartedBy)), formatOptionalTime(task.DoneAt),
		string(task.ID))
	if err != nil {
		return fmt.Errorf("update task %s: %w", task.ID, err)
	}
	return requireOneRow(res, fmt.Sprintf("update task %s", task.ID))
}

// Delete implements domain.TaskRepository.
func (r *taskRepository) Delete(ctx context.Context, id domain.TaskID) error {
	res, err := conn(ctx, r.db).ExecContext(ctx, "DELETE FROM tasks WHERE id = ?", string(id))
	if err != nil {
		return fmt.Errorf("delete task %s: %w", id, err)
	}
	return requireOneRow(res, fmt.Sprintf("delete task %s", id))
}

// MaxShortID implements domain.TaskRepository.
func (r *taskRepository) MaxShortID(ctx context.Context) (domain.ShortID, error) {
	var maxID sql.NullInt64
	if err := conn(ctx, r.db).QueryRowContext(ctx, "SELECT MAX(short_id) FROM tasks").Scan(&maxID); err != nil {
		return 0, fmt.Errorf("find highest task number: %w", err)
	}
	return domain.ShortID(maxID.Int64), nil
}

// Renumber implements domain.TaskRepository.
func (r *taskRepository) Renumber(ctx context.Context) error {
	q := conn(ctx, r.db)
	// Clear every number first so that the unique index never sees two tasks
	// holding the same number halfway through.
	if _, err := q.ExecContext(ctx, "UPDATE tasks SET short_id = NULL WHERE short_id IS NOT NULL"); err != nil {
		return fmt.Errorf("clear task numbers: %w", err)
	}
	_, err := q.ExecContext(ctx, `
		UPDATE tasks SET short_id = (
			SELECT n FROM (
				SELECT id, ROW_NUMBER() OVER (ORDER BY created_at, id) AS n
				FROM tasks WHERE done_at IS NULL
			) AS numbered WHERE numbered.id = tasks.id
		)
		WHERE done_at IS NULL`)
	if err != nil {
		return fmt.Errorf("number pending tasks: %w", err)
	}
	return nil
}

// MoveToProject implements domain.TaskRepository.
func (r *taskRepository) MoveToProject(ctx context.Context, from, to domain.ProjectID) (int, error) {
	res, err := conn(ctx, r.db).ExecContext(ctx, "UPDATE tasks SET project_id = ? WHERE project_id = ?",
		nullString(string(to)), string(from))
	if err != nil {
		return 0, fmt.Errorf("move tasks from project %s to %s: %w", from, to, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("move tasks from project %s to %s: %w", from, to, err)
	}
	return int(n), nil
}

// PendingBranches implements domain.TaskRepository.
func (r *taskRepository) PendingBranches(ctx context.Context, projectID domain.ProjectID) ([]domain.Branch, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx,
		`SELECT DISTINCT branch FROM tasks
		 WHERE project_id = ? AND branch IS NOT NULL AND done_at IS NULL ORDER BY branch`,
		string(projectID))
	if err != nil {
		return nil, fmt.Errorf("list branches of project %s: %w", projectID, err)
	}
	defer closeQuietly(rows)
	var branches []domain.Branch
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, fmt.Errorf("list branches of project %s: %w", projectID, err)
		}
		branches = append(branches, domain.Branch(b))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list branches of project %s: %w", projectID, err)
	}
	return branches, nil
}

// PendingCounts implements domain.TaskRepository.
func (r *taskRepository) PendingCounts(ctx context.Context) (map[domain.ProjectID]int, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx,
		"SELECT project_id, COUNT(*) FROM tasks WHERE done_at IS NULL GROUP BY project_id")
	if err != nil {
		return nil, fmt.Errorf("count pending tasks: %w", err)
	}
	defer closeQuietly(rows)
	counts := map[domain.ProjectID]int{}
	for rows.Next() {
		var projectID sql.NullString
		var n int
		if err := rows.Scan(&projectID, &n); err != nil {
			return nil, fmt.Errorf("count pending tasks: %w", err)
		}
		counts[domain.ProjectID(projectID.String)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count pending tasks: %w", err)
	}
	return counts, nil
}

func (r *taskRepository) query(ctx context.Context, stmt string, args ...any) ([]domain.Task, error) {
	rows, err := conn(ctx, r.db).QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)
	var tasks []domain.Task
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return tasks, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(s scanner) (domain.Task, error) {
	var (
		id, text, actor, createdAt     string
		shortID                        sql.NullInt64
		projectID, branch, doneAtValue sql.NullString
		description                    sql.NullString
		startedAtValue, startedBy      sql.NullString
	)
	err := s.Scan(&id, &shortID, &projectID, &branch, &text, &description, &actor, &createdAt,
		&startedAtValue, &startedBy, &doneAtValue)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Task{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Task{}, err
	}
	parsedActor, err := domain.ParseActor(actor)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	created, err := parseTime(createdAt)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	doneAt, err := parseOptionalTime(doneAtValue)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	startedAt, err := parseOptionalTime(startedAtValue)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s: %w", id, err)
	}
	var starter domain.Actor
	if startedBy.Valid {
		if starter, err = domain.ParseActor(startedBy.String); err != nil {
			return domain.Task{}, fmt.Errorf("task %s: started by: %w", id, err)
		}
	}
	return domain.Task{
		ID:          domain.TaskID(id),
		ShortID:     domain.ShortID(shortID.Int64),
		ProjectID:   domain.ProjectID(projectID.String),
		Branch:      domain.Branch(branch.String),
		Text:        text,
		Description: description.String,
		Actor:       parsedActor,
		CreatedAt:   created,
		StartedAt:   startedAt,
		StartedBy:   starter,
		DoneAt:      doneAt,
	}, nil
}

func nullShortID(id domain.ShortID) sql.NullInt64 {
	return sql.NullInt64{Int64: int64(id), Valid: id != 0}
}

func requireOneRow(res sql.Result, action string) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", action, domain.ErrNotFound)
	}
	return nil
}
