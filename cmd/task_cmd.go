package cmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/usecase"
)

func newAddCmd(a *app) *cobra.Command {
	var branch, inbox bool
	var description string
	cmd := &cobra.Command{
		Use:   "add <text...>",
		Short: "Add a task to the current project, or to the inbox outside a repository",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			dir, err := a.getwd()
			if err != nil {
				return err
			}
			target := usecase.AddTarget_Default
			switch {
			case branch:
				target = usecase.AddTarget_Branch
			case inbox:
				target = usecase.AddTarget_Inbox
			}
			task, err := s.Tasks.Add(ctx, usecase.AddInput{
				Dir:         dir,
				Text:        strings.Join(args, " "),
				Description: description,
				Target:      target,
				Actor:       s.cfg.Actor,
				Now:         a.deps.Now(),
			})
			if err != nil {
				return err
			}
			return a.printTask(task, "added")
		},
	}
	cmd.Flags().BoolVarP(&branch, "branch", "b", false, "only on the current branch")
	cmd.Flags().BoolVarP(&inbox, "inbox", "i", false, "to the personal inbox")
	cmd.Flags().StringVarP(&description, "description", "m", "", "a longer Markdown description (background, acceptance criteria, a checklist)")
	cmd.MarkFlagsMutuallyExclusive("branch", "inbox")
	return cmd
}

type listFlags struct {
	all        bool
	done       bool
	inbox      bool
	everywhere bool
}

func addListFlags(cmd *cobra.Command, f *listFlags) {
	cmd.Flags().BoolVarP(&f.all, "all", "a", false, "tasks of every branch")
	cmd.Flags().BoolVarP(&f.done, "done", "d", false, "include completed tasks")
	cmd.Flags().BoolVarP(&f.inbox, "inbox", "i", false, "the personal inbox")
	cmd.Flags().BoolVarP(&f.everywhere, "everywhere", "e", false, "every project and the inbox")
	cmd.MarkFlagsMutuallyExclusive("inbox", "everywhere")
}

func newListCmd(a *app) *cobra.Command {
	var f listFlags
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List pending tasks of the current project (shared and this branch)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runList(cmd.Context(), a, f)
		},
	}
	addListFlags(cmd, &f)
	return cmd
}

func runList(ctx context.Context, a *app, f listFlags) error {
	s, err := a.open(ctx)
	if err != nil {
		return err
	}
	dir, err := a.getwd()
	if err != nil {
		return err
	}
	in := usecase.ListInput{Dir: dir, Scope: usecase.ListScope_Current, AllBranches: f.all, IncludeDone: f.done}
	switch {
	case f.inbox:
		in.Scope = usecase.ListScope_Inbox
	case f.everywhere:
		in.Scope = usecase.ListScope_Everywhere
	}

	// Only a person's listing renumbers: programs list on every turn and
	// would otherwise keep moving the numbers people type.
	var result usecase.ListResult
	if a.flags.json {
		result, err = s.Tasks.List(ctx, in)
	} else {
		result, err = s.Tasks.ListRenumbered(ctx, in)
	}
	if err != nil {
		return err
	}
	a.printStaleBranches(result.StaleBranches)
	if a.flags.json {
		return a.printJSON(newListView(result))
	}
	a.printListText(result)
	return nil
}

// refFlags are the flags of done, undo and remove: the same reach as `ndo list`,
// so a task number only names a task that list would show.
type refFlags struct {
	all        bool
	inbox      bool
	everywhere bool
}

func addRefFlags(cmd *cobra.Command, f *refFlags) {
	cmd.Flags().BoolVarP(&f.all, "all", "a", false, "numbers reach tasks of every branch")
	cmd.Flags().BoolVarP(&f.inbox, "inbox", "i", false, "only tasks in the personal inbox (by number or id)")
	cmd.Flags().BoolVarP(&f.everywhere, "everywhere", "e", false, "numbers reach every project and the inbox")
	cmd.MarkFlagsMutuallyExclusive("inbox", "everywhere")
}

// taskArgs is how many tasks a command takes.
type taskArgs int

const (
	// taskArgs_One is a command that takes one task (show, update).
	taskArgs_One taskArgs = iota
	// taskArgs_Many is a command that takes several tasks (done, undo, remove).
	taskArgs_Many
)

// completeTasks completes task numbers for a command whose arguments are
// tasks, offering "<number>\t<title>" for the tasks the command's flags
// reach.
func (a *app) completeTasks(f *refFlags, status usecase.CandidateStatus, takes taskArgs) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch takes {
		case taskArgs_One:
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
		case taskArgs_Many:
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		tasks, err := a.candidates(cmd.Context(), *f, args, status)
		if err != nil {
			// Completion runs on every Tab press; an error (no database yet,
			// a bad setting, not readable) must not print into the
			// person's command line, so it just offers nothing.
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var completions []cobra.Completion
		for _, t := range tasks {
			number := strconv.Itoa(int(t.ShortID))
			if strings.HasPrefix(number, toComplete) {
				completions = append(completions, cobra.CompletionWithDesc(number, taskTitle(t)))
			}
		}
		return completions, cobra.ShellCompDirectiveNoFileComp
	}
}

// completeBranches completes the branch of `ndo branch share/drop`,
// offering "<branch>\t<N> pending" for branches with pending tasks.
func (a *app) completeBranches(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	branches, err := a.branchCandidates(cmd.Context())
	if err != nil {
		// Completion must not print into the person's command line; on any
		// error (no database yet, a bad setting) it offers nothing.
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var completions []cobra.Completion
	for _, b := range branches {
		if strings.HasPrefix(string(b.Branch), toComplete) {
			completions = append(completions, cobra.CompletionWithDesc(string(b.Branch), fmt.Sprintf("%d pending", b.Pending)))
		}
	}
	return completions, cobra.ShellCompDirectiveNoFileComp
}

func (a *app) branchCandidates(ctx context.Context) ([]usecase.BranchCount, error) {
	s, err := a.openReadOnly(ctx)
	if err != nil {
		return nil, err
	}
	dir, err := a.getwd()
	if err != nil {
		return nil, err
	}
	return s.Tasks.PendingBranches(ctx, dir)
}

func (a *app) candidates(ctx context.Context, f refFlags, typed []string, status usecase.CandidateStatus) ([]domain.Task, error) {
	s, err := a.openReadOnly(ctx)
	if err != nil {
		return nil, err
	}
	refs, err := a.taskRefs(f, typed)
	if err != nil {
		return nil, err
	}
	return s.Tasks.Candidates(ctx, usecase.CandidatesInput{Tasks: refs, Status: status})
}

func (a *app) taskRefs(f refFlags, refs []string) (usecase.TaskRefs, error) {
	dir, err := a.getwd()
	if err != nil {
		return usecase.TaskRefs{}, err
	}
	in := usecase.TaskRefs{Dir: dir, Refs: refs, Scope: usecase.ListScope_Current, AllBranches: f.all}
	switch {
	case f.inbox:
		in.Scope = usecase.ListScope_Inbox
	case f.everywhere:
		in.Scope = usecase.ListScope_Everywhere
	}
	return in, nil
}

func newDoneCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "done <id...>",
		Short:             "Complete tasks (by number or id prefix)",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Open, taskArgs_Many),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			tasks, err := s.Tasks.Done(ctx, in, a.deps.Now())
			if err != nil {
				return err
			}
			return a.printTasks(tasks, "completed")
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newUndoCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "undo <id...>",
		Short:             "Make completed tasks pending again",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Done, taskArgs_Many),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			tasks, err := s.Tasks.Undo(ctx, in)
			if err != nil {
				return err
			}
			return a.printTasks(tasks, "reopened")
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newStartCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "start <id...>",
		Short:             "Mark tasks in progress",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Pending, taskArgs_Many),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			tasks, err := s.Tasks.Start(ctx, in, s.cfg.Actor, a.deps.Now())
			if err != nil {
				return err
			}
			return a.printTasks(tasks, "started")
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newStopCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "stop <id...>",
		Short:             "Make tasks in progress pending again",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_InProgress, taskArgs_Many),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			tasks, err := s.Tasks.Stop(ctx, in)
			if err != nil {
				return err
			}
			return a.printTasks(tasks, "stopped")
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newRemoveCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "remove <id...>",
		Aliases:           []string{"rm"},
		Short:             "Delete tasks",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Any, taskArgs_Many),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			tasks, err := s.Tasks.Remove(ctx, in)
			if err != nil {
				return err
			}
			return a.printTasks(tasks, "removed")
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newShowCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:               "show <id>",
		Short:             "Print a task with its whole description",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Any, taskArgs_One),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			in, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			shown, err := s.Tasks.Show(ctx, in)
			if err != nil {
				return err
			}
			return a.printTaskDetail(shown)
		},
	}
	addRefFlags(cmd, &f)
	return cmd
}

func newUpdateCmd(a *app) *cobra.Command {
	var f refFlags
	var title, description string
	cmd := &cobra.Command{
		Use:               "update <id>",
		Short:             "Change the title or description of a task",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Any, taskArgs_One),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			refs, err := a.taskRefs(f, args)
			if err != nil {
				return err
			}
			in := usecase.UpdateInput{Task: refs}
			if cmd.Flags().Changed("title") {
				in.Title = &title
			}
			if cmd.Flags().Changed("description") {
				in.Description = &description
			}
			task, err := s.Tasks.Update(ctx, in)
			if err != nil {
				return err
			}
			return a.printTask(task, "updated")
		},
	}
	addRefFlags(cmd, &f)
	cmd.Flags().StringVarP(&title, "title", "t", "", "the new title")
	cmd.Flags().StringVarP(&description, "description", "m", "", `the new description; "" removes it`)
	return cmd
}

func newBranchCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "branch",
		Short: "Handle tasks of a branch in the current project",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:               "share <branch>",
			Short:             "Make a branch's tasks shared by every branch",
			Args:              cobra.ExactArgs(1),
			ValidArgsFunction: a.completeBranches,
			RunE: func(cmd *cobra.Command, args []string) error {
				return runBranch(cmd.Context(), a, args[0], "shared", (*usecase.TaskUsecase).ShareBranch)
			},
		},
		&cobra.Command{
			Use:               "drop <branch>",
			Short:             "Delete a branch's tasks",
			Args:              cobra.ExactArgs(1),
			ValidArgsFunction: a.completeBranches,
			RunE: func(cmd *cobra.Command, args []string) error {
				return runBranch(cmd.Context(), a, args[0], "deleted", (*usecase.TaskUsecase).DropBranch)
			},
		},
	)
	return cmd
}

func runBranch(
	ctx context.Context,
	a *app,
	branch, verb string,
	run func(*usecase.TaskUsecase, context.Context, string, string) ([]domain.Task, error),
) error {
	s, err := a.open(ctx)
	if err != nil {
		return err
	}
	dir, err := a.getwd()
	if err != nil {
		return err
	}
	tasks, err := run(s.Tasks, ctx, dir, branch)
	if err != nil {
		return err
	}
	if a.flags.json {
		return a.printJSON(tasksView{Tasks: newTaskViews(tasks)})
	}
	a.printf("%s %d task(s) of branch %s\n", verb, len(tasks), branch)
	return nil
}
