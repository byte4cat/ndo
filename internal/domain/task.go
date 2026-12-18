package domain

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// TaskID is the permanent id of a task: a lowercase UUID.
type TaskID string

// ShortID is the human-facing task number; zero means the task has none.
type ShortID int

// Branch is the git branch a task belongs to; the empty value means the task
// is shared by every branch.
type Branch string

// Branch_Shared is the value of a task visible on every branch.
const Branch_Shared Branch = ""

// IsShared reports whether b means "every branch".
func (b Branch) IsShared() bool { return b == Branch_Shared }

// Actor is who created a task.
type Actor string

const (
	// Actor_Human is a person at the terminal.
	Actor_Human Actor = "human"
	// Actor_Agent is a coding agent.
	Actor_Agent Actor = "agent"
)

// ParseActor converts s into an Actor; unknown values are an error.
func ParseActor(s string) (Actor, error) {
	switch Actor(s) {
	case Actor_Human, Actor_Agent:
		return Actor(s), nil
	default:
		return "", fmt.Errorf("%w: unknown actor %q (want %q or %q)", ErrInvalidInput, s, Actor_Human, Actor_Agent)
	}
}

// Task is one item on a to-do list.
type Task struct {
	ID        TaskID
	ShortID   ShortID
	ProjectID ProjectID // ProjectID_Inbox for the personal inbox
	Branch    Branch
	Text      string // the title: one line
	// Description is an optional Markdown body (background, acceptance
	// criteria, a checklist); empty when the task has none. It is always
	// held normalized (see NormalizeDescription).
	Description string
	Actor       Actor
	CreatedAt   time.Time
	DoneAt      time.Time // zero while the task is pending
}

// IsDone reports whether the task has been completed.
func (t Task) IsDone() bool { return !t.DoneAt.IsZero() }

// HasDescription reports whether the task has a description.
func (t Task) HasDescription() bool { return t.Description != "" }

// NormalizeDescription is the form a description is stored in: line endings
// are "\n", trailing whitespace is removed from every line, and blank lines
// at the start and end are dropped. Indentation is kept, so nested
// checklists survive. A description of only whitespace becomes empty.
func NormalizeDescription(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRightFunc(line, unicode.IsSpace)
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// MinIDPrefixLen is the shortest UUID prefix accepted as a reference, so a
// prefix cannot be confused with a short id typed by a person.
const MinIDPrefixLen = 4

// NormalizeIDPrefix lowercases a UUID prefix and checks that it is long enough
// and only uses UUID characters.
func NormalizeIDPrefix(s string) (string, error) {
	p := strings.ToLower(s)
	if len(p) < MinIDPrefixLen {
		return "", fmt.Errorf("%w: id prefix %q is shorter than %d characters", ErrInvalidInput, s, MinIDPrefixLen)
	}
	for _, r := range p {
		isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')
		if !isHex && r != '-' {
			return "", fmt.Errorf("%w: %q is not a task number or id prefix", ErrInvalidInput, s)
		}
	}
	return p, nil
}

// NewTaskID returns a new random (version 4) task id.
func NewTaskID() (TaskID, error) {
	id, err := newUUID()
	return TaskID(id), err
}

// newUUID returns a random (version 4) UUID in its lowercase, hyphenated
// text form. Random rather than time-ordered (version 7): people type id
// prefixes, and version 7 ids made within a minute share their first 8
// characters.
func newUUID() (string, error) {
	id, err := uuid.NewRandom()
	if err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return id.String(), nil
}
