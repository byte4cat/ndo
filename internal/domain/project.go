package domain

import (
	"path/filepath"
	"time"
)

// ProjectID is the permanent id of a project: a lowercase UUID.
type ProjectID string

// ProjectID_Inbox is the ProjectID of tasks in the personal inbox.
const ProjectID_Inbox ProjectID = ""

// NewProjectID returns a new random (version 4) project id.
func NewProjectID() (ProjectID, error) {
	id, err := newUUID()
	return ProjectID(id), err
}

// ProjectShortIDLen is how many leading characters of a project id are shown
// to people.
const ProjectShortIDLen = 8

// Short returns the abbreviated id shown to people.
func (id ProjectID) Short() string {
	if len(id) <= ProjectShortIDLen {
		return string(id)
	}
	return string(id[:ProjectShortIDLen])
}

// Project is one git repository, shared by all its clones and worktrees.
type Project struct {
	ID         ProjectID
	RootCommit string // empty for a project created by split
	RemoteURL  string // origin, without credentials; may be empty
	Path       string // main checkout where the project was last seen
	CreatedAt  time.Time
}

// Name is the folder name of the main checkout.
func (p Project) Name() string { return filepath.Base(p.Path) }

// ProjectSummary is a project with its number of pending tasks.
type ProjectSummary struct {
	Project      Project
	PendingCount int
}

// Checkout is what ndo learns about the git checkout it runs in.
type Checkout struct {
	Dir             string // the directory ndo was run from
	RootCommit      string // empty when the repository has no commits
	Branch          Branch // Branch_Shared when HEAD is detached
	MainPath        string // the main worktree of the repository
	RemoteURL       string // origin, without credentials
	LinkedProjectID ProjectID
}

// HasCommits reports whether the repository has at least one commit.
func (c Checkout) HasCommits() bool { return c.RootCommit != "" }

// IsDetached reports whether HEAD is not on a branch.
func (c Checkout) IsDetached() bool { return c.Branch.IsShared() }
