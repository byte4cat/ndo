package domain

import "context"

// TaskQuery selects tasks. The zero value selects the pending inbox tasks on
// every branch.
type TaskQuery struct {
	AllProjects bool      // every project and the inbox; ProjectID is ignored
	ProjectID   ProjectID // ProjectID_Inbox for the inbox
	AllBranches bool      // otherwise only shared tasks and those on Branch
	Branch      Branch
	IncludeDone bool
}

// Transactor runs work in one database transaction.
type Transactor interface {
	// WithinTx runs fn in a write transaction that is committed when fn
	// returns nil; repositories called with the ctx given to fn use it.
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// TaskRepository stores tasks.
type TaskRepository interface {
	// Create inserts a new task.
	Create(ctx context.Context, task Task) error
	// Get returns the task with this id or ErrNotFound.
	Get(ctx context.Context, id TaskID) (Task, error)
	// FindByShortID returns the task holding this number or ErrNotFound.
	FindByShortID(ctx context.Context, shortID ShortID) (Task, error)
	// FindByIDPrefix returns every task whose id starts with the lowercase prefix.
	FindByIDPrefix(ctx context.Context, prefix string) ([]Task, error)
	// List returns the matching tasks, oldest first.
	List(ctx context.Context, query TaskQuery) ([]Task, error)
	// Update overwrites every field of an existing task; ErrNotFound if it is gone.
	Update(ctx context.Context, task Task) error
	// Delete removes a task; ErrNotFound if it is gone.
	Delete(ctx context.Context, id TaskID) error
	// MaxShortID returns the highest number in use, or zero.
	MaxShortID(ctx context.Context) (ShortID, error)
	// Renumber gives pending tasks 1..n by creation time and takes the
	// numbers away from completed tasks.
	Renumber(ctx context.Context) error
	// MoveToProject moves every task of one project to another and returns
	// how many moved.
	MoveToProject(ctx context.Context, from, to ProjectID) (int, error)
	// PendingBranches returns the distinct branches of a project's pending
	// branch-only tasks.
	PendingBranches(ctx context.Context, projectID ProjectID) ([]Branch, error)
	// PendingCounts returns the number of pending tasks per project, the
	// inbox under ProjectID_Inbox.
	PendingCounts(ctx context.Context) (map[ProjectID]int, error)
}

// ProjectRepository stores projects.
type ProjectRepository interface {
	// Create inserts a new project.
	Create(ctx context.Context, project Project) error
	// Get returns the project with this id or ErrNotFound.
	Get(ctx context.Context, id ProjectID) (Project, error)
	// FindByRootCommit returns the project identified by a root commit or ErrNotFound.
	FindByRootCommit(ctx context.Context, rootCommit string) (Project, error)
	// FindByIDPrefix returns every project whose id starts with the lowercase prefix.
	FindByIDPrefix(ctx context.Context, prefix string) ([]Project, error)
	// List returns every project ordered by path.
	List(ctx context.Context) ([]Project, error)
	// Update overwrites every field of an existing project; ErrNotFound if it is gone.
	Update(ctx context.Context, project Project) error
	// Delete removes a project that no longer has tasks; ErrNotFound if it is gone.
	Delete(ctx context.Context, id ProjectID) error
}

// Backupper copies the whole database.
type Backupper interface {
	// Backup writes a consistent copy of the database to path, which must
	// not exist yet (ErrAlreadyExists).
	Backup(ctx context.Context, path string) error
}

// Git reads and links git checkouts.
type Git interface {
	// Inspect describes the checkout containing dir; ErrNotRepository outside one.
	Inspect(ctx context.Context, dir string) (Checkout, error)
	// LocalBranches returns the branches that exist in the checkout's repository.
	LocalBranches(ctx context.Context, dir string) ([]Branch, error)
	// LinkProject records in the repository's local config which project the
	// checkout belongs to, overriding the root commit.
	LinkProject(ctx context.Context, dir string, id ProjectID) error
}

// Editor lets a person edit a file.
type Editor interface {
	// Edit opens path in the person's editor and returns once they close it.
	Edit(ctx context.Context, path string) error
}
