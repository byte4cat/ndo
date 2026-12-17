package domain

import (
	"errors"
	"fmt"
)

// Errors that commands can return. Callers wrap them with details and test
// for them with errors.Is.
var (
	// ErrNotFound is returned by repositories when a row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrInvalidInput is a bad argument from the user.
	ErrInvalidInput = errors.New("invalid input")
	// ErrTaskNotFound is a task reference that matches nothing.
	ErrTaskNotFound = errors.New("no such task")
	// ErrAmbiguousRef is a reference that matches more than one task or project.
	ErrAmbiguousRef = errors.New("ambiguous reference")
	// ErrProjectNotFound is a project reference that matches nothing.
	ErrProjectNotFound = errors.New("no such project")
	// ErrNotRepository means the command needs a git repository.
	ErrNotRepository = errors.New("not inside a git repository")
	// ErrNoCommits means the repository has no commit to identify it by.
	ErrNoCommits = errors.New("repository has no commits yet")
	// ErrDetachedHead means HEAD is not on a branch.
	ErrDetachedHead = errors.New("HEAD is detached")
	// ErrAlreadyExists is a target that must not exist yet.
	ErrAlreadyExists = errors.New("already exists")
	// ErrConflict is a state change that does not apply to the current state.
	ErrConflict = errors.New("conflict")
	// ErrEditFormat is an edited document ndo cannot read.
	ErrEditFormat = errors.New("cannot read edited file")
)

// EditFormatError reports where an edited document is malformed and where
// the person's text was kept.
type EditFormatError struct {
	Line     int    // 1-based line number in the edited document
	Reason   string // what is wrong with the line
	KeptPath string // the file that still holds the edited text
}

// Error implements error.
func (e *EditFormatError) Error() string {
	return fmt.Sprintf("%s: line %d: %s; nothing was changed, your edits are kept in %s",
		ErrEditFormat, e.Line, e.Reason, e.KeptPath)
}

// Unwrap lets errors.Is match ErrEditFormat.
func (e *EditFormatError) Unwrap() error { return ErrEditFormat }
