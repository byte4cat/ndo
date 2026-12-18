package cmd

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/usecase"
)

// The JSON views below are a contract with programs (the Claude Code mod):
// fields may be added, never renamed or removed.

type taskView struct {
	ID        string  `json:"id"`
	ProjectID *string `json:"projectId"` // null for the inbox
	Branch    *string `json:"branch"`    // null when shared by every branch
	Text      string  `json:"text"`
	// Description is the task's Markdown body; null when it has none.
	Description *string    `json:"description"`
	Actor       string     `json:"actor"`
	CreatedAt   time.Time  `json:"createdAt"`
	DoneAt      *time.Time `json:"doneAt"` // null until done
	// StartedAt and StartedBy say who started the task and when; null
	// unless it was started and not reopened since (kept once done).
	StartedAt *time.Time `json:"startedAt"`
	StartedBy *string    `json:"startedBy"`
	// Status is pending, in_progress or done.
	Status string `json:"status"`
}

type projectView struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	RootCommit   *string `json:"rootCommit"` // null for a split project
	RemoteURL    *string `json:"remoteUrl"`
	Path         string  `json:"path"`
	PendingCount *int    `json:"pendingCount,omitempty"`
}

type singleTaskView struct {
	Task taskView `json:"task"`
}

type tasksView struct {
	Tasks []taskView `json:"tasks"`
}

type listView struct {
	Tasks []taskView `json:"tasks"`
	// Projects are the projects the tasks belong to.
	Projects      []projectView `json:"projects"`
	StaleBranches []string      `json:"staleBranches"`
	// Scope is where the tasks come from: project, untracked, inbox or everywhere.
	Scope string `json:"scope"`
	// CurrentProject is the listed project; null unless scope is project.
	CurrentProject *projectView `json:"currentProject"`
	// CurrentBranch is the checked-out branch for project and untracked;
	// null when detached or outside a repository.
	CurrentBranch *string `json:"currentBranch"`
}

type projectsView struct {
	Projects     []projectView `json:"projects"`
	InboxPending int           `json:"inboxPendingCount"`
}

type relinkView struct {
	Project       projectView  `json:"project"`
	MergedProject *projectView `json:"mergedProject"`
	MovedTasks    int          `json:"movedTasks"`
	// LinkedByConfig is true when the checkout was linked through git config
	// instead of by root commit; nothing is merged then.
	LinkedByConfig bool `json:"linkedByConfig"`
}

type singleProjectView struct {
	Project projectView `json:"project"`
}

type editView struct {
	Added   []taskView `json:"added"`
	Updated []taskView `json:"updated"`
	Removed []taskView `json:"removed"`
	Skipped []taskView `json:"skipped"`
}

type backupView struct {
	Path string `json:"path"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func newTaskView(t domain.Task) taskView {
	v := taskView{
		ID:          string(t.ID),
		ProjectID:   optional(string(t.ProjectID)),
		Branch:      optional(string(t.Branch)),
		Text:        t.Text,
		Description: optional(t.Description),
		Actor:       string(t.Actor),
		Status:      string(t.Status()),
		CreatedAt:   t.CreatedAt.UTC(),
	}
	if t.IsDone() {
		doneAt := t.DoneAt.UTC()
		v.DoneAt = &doneAt
	}
	if !t.StartedAt.IsZero() {
		startedAt := t.StartedAt.UTC()
		v.StartedAt = &startedAt
		v.StartedBy = optional(string(t.StartedBy))
	}
	return v
}

func newTaskViews(tasks []domain.Task) []taskView {
	views := make([]taskView, 0, len(tasks))
	for _, t := range tasks {
		views = append(views, newTaskView(t))
	}
	return views
}

func newProjectView(p domain.Project) projectView {
	return projectView{
		ID:         string(p.ID),
		Name:       p.Name(),
		RootCommit: optional(p.RootCommit),
		RemoteURL:  optional(p.RemoteURL),
		Path:       p.Path,
	}
}

func newListView(result usecase.ListResult) listView {
	v := listView{
		Tasks:         []taskView{},
		Projects:      []projectView{},
		StaleBranches: []string{},
		Scope:         string(result.Place),
		CurrentBranch: optional(string(result.CurrentBranch)),
	}
	if result.CurrentProject.ID != domain.ProjectID_Inbox {
		current := newProjectView(result.CurrentProject)
		v.CurrentProject = &current
	}
	for _, g := range result.Groups {
		if !g.IsInbox && g.Project.ID != domain.ProjectID_Inbox {
			v.Projects = append(v.Projects, newProjectView(g.Project))
		}
		v.Tasks = append(v.Tasks, newTaskViews(g.Tasks)...)
	}
	for _, b := range result.StaleBranches {
		v.StaleBranches = append(v.StaleBranches, string(b))
	}
	return v
}

func (a *app) printJSON(v any) error {
	enc := json.NewEncoder(a.deps.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("write JSON: %w", err)
	}
	return nil
}

func (a *app) printf(format string, args ...any) {
	fmt.Fprintf(a.deps.Stdout, format, args...)
}

func (a *app) warnf(format string, args ...any) {
	fmt.Fprintf(a.deps.Stderr, "ndo: "+format+"\n", args...)
}

func (a *app) printTask(t domain.Task, verb string) error {
	if a.flags.json {
		return a.printJSON(singleTaskView{Task: newTaskView(t)})
	}
	a.printf("%s %s: %s%s\n", verb, t.Label(), taskTitle(t), taskTags(t))
	return nil
}

func (a *app) printTasks(tasks []domain.Task, verb string) error {
	if a.flags.json {
		return a.printJSON(tasksView{Tasks: newTaskViews(tasks)})
	}
	for _, t := range tasks {
		a.printf("%s %s: %s\n", verb, t.Label(), taskTitle(t))
	}
	return nil
}

// descriptionMark follows the title of a task that has a description.
const descriptionMark = " ≡"

// taskTitle is the title of a task, marked when it has a description that
// `ndo show` would print.
func taskTitle(t domain.Task) string {
	if t.HasDescription() {
		return t.Text + descriptionMark
	}
	return t.Text
}

// taskTags marks the branch of a branch-only task and tasks an agent created.
func taskTags(t domain.Task) string {
	var tags []string
	if !t.Branch.IsShared() {
		tags = append(tags, "@"+string(t.Branch))
	}
	if t.Actor == domain.Actor_Agent {
		tags = append(tags, "(agent)")
	}
	if len(tags) == 0 {
		return ""
	}
	return "  " + strings.Join(tags, " ")
}

func (a *app) printListText(result usecase.ListResult) {
	for i, g := range result.Groups {
		if i > 0 {
			a.printf("\n")
		}
		a.printf("%s\n", groupTitle(g))
		if len(g.Tasks) == 0 {
			a.printf("  no tasks\n")
			continue
		}
		width := 1
		for _, t := range g.Tasks {
			width = max(width, len(strconv.Itoa(int(t.ShortID))))
		}
		for _, t := range inProgressFirst(g.Tasks) {
			mark := ""
			switch {
			case t.IsDone():
				mark = "✓"
			case t.ShortID != 0:
				mark = strconv.Itoa(int(t.ShortID))
			}
			started := ""
			if t.Status() == domain.TaskStatus_InProgress {
				started = inProgressMark
			}
			a.printf("  %*s  %s%s%s\n", width, mark, started, taskTitle(t), taskTags(t))
		}
	}
	if len(result.Groups) == 0 {
		a.printf("no tasks\n")
	}
}

// showTimeLayout is how `ndo show` prints times, in the local time zone.
const showTimeLayout = "2006-01-02 15:04:05 MST"

func (a *app) printTaskDetail(shown usecase.ShowResult) error {
	t := shown.Task
	if a.flags.json {
		return a.printJSON(singleTaskView{Task: newTaskView(t)})
	}
	label := t.Label()
	if t.IsDone() {
		label = "✓"
	}
	var status string
	switch t.Status() {
	case domain.TaskStatus_Pending:
		status = "pending"
	case domain.TaskStatus_InProgress:
		status = fmt.Sprintf("in progress (started by %s)", t.StartedBy)
	case domain.TaskStatus_Done:
		status = "done"
	default:
		return fmt.Errorf("task %s: unknown status %q", t.ID, t.Status())
	}
	branch := "shared"
	if !t.Branch.IsShared() {
		branch = string(t.Branch)
	}
	w := tabwriter.NewWriter(a.deps.Stdout, 0, 0, 1, ' ', 0)
	fmt.Fprintf(w, "%s  %s\n", label, t.Text)
	fmt.Fprintf(w, "id:\t%s\n", t.ID)
	list := "inbox"
	if t.ProjectID != domain.ProjectID_Inbox {
		list = shown.Project.Name()
	}
	fmt.Fprintf(w, "list:\t%s\n", list)
	fmt.Fprintf(w, "status:\t%s\n", status)
	fmt.Fprintf(w, "branch:\t%s\n", branch)
	fmt.Fprintf(w, "actor:\t%s\n", t.Actor)
	fmt.Fprintf(w, "created:\t%s\n", t.CreatedAt.Local().Format(showTimeLayout))
	if !t.StartedAt.IsZero() {
		fmt.Fprintf(w, "started:\t%s\n", t.StartedAt.Local().Format(showTimeLayout))
	}
	if t.IsDone() {
		fmt.Fprintf(w, "done:\t%s\n", t.DoneAt.Local().Format(showTimeLayout))
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("write task %s: %w", t.ID, err)
	}
	if t.HasDescription() {
		a.printf("\n%s\n", t.Description)
	}
	return nil
}

// inProgressMark starts the title of a task in progress in `ndo list`.
const inProgressMark = "◐ "

// inProgressFirst puts the tasks in progress first, keeping the order
// within each part.
func inProgressFirst(tasks []domain.Task) []domain.Task {
	sorted := slices.Clone(tasks)
	slices.SortStableFunc(sorted, func(x, y domain.Task) int {
		xStarted := x.Status() == domain.TaskStatus_InProgress
		yStarted := y.Status() == domain.TaskStatus_InProgress
		switch {
		case xStarted && !yStarted:
			return -1
		case !xStarted && yStarted:
			return 1
		default:
			return 0
		}
	})
	return sorted
}

func groupTitle(g usecase.TaskGroup) string {
	if g.IsInbox {
		return "inbox"
	}
	return g.Project.Name()
}

func (a *app) printStaleBranches(branches []domain.Branch) {
	for _, b := range branches {
		a.warnf("branch %q no longer exists but has pending tasks; "+
			"run `ndo branch share %s` to share them with every branch or `ndo branch drop %s` to delete them",
			b, b, b)
	}
}

func (a *app) printProjects(list usecase.ProjectList) error {
	if a.flags.json {
		v := projectsView{Projects: []projectView{}, InboxPending: list.InboxPending}
		for _, s := range list.Projects {
			pv := newProjectView(s.Project)
			pv.PendingCount = &s.PendingCount
			v.Projects = append(v.Projects, pv)
		}
		return a.printJSON(v)
	}
	w := tabwriter.NewWriter(a.deps.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tPENDING\tREMOTE\tPATH")
	for _, s := range list.Projects {
		remote := s.Project.RemoteURL
		if remote == "" {
			remote = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", s.Project.ID.Short(), s.Project.Name(), s.PendingCount, remote, s.Project.Path)
	}
	fmt.Fprintf(w, "-\tinbox\t%d\t-\t-\n", list.InboxPending)
	if err := w.Flush(); err != nil {
		return fmt.Errorf("write project list: %w", err)
	}
	return nil
}
