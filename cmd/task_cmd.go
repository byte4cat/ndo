package cmd

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/domain"
	"github.com/byte4cat/ndo/internal/usecase"
)

func newAddCmd(a *app) *cobra.Command {
	var branch, inbox bool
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
				Dir:    dir,
				Text:   strings.Join(args, " "),
				Target: target,
				Actor:  s.cfg.Actor,
				Now:    a.deps.Now(),
			})
			if err != nil {
				return err
			}
			return a.printTask(task, "added")
		},
	}
	cmd.Flags().BoolVarP(&branch, "branch", "b", false, "only on the current branch")
	cmd.Flags().BoolVarP(&inbox, "inbox", "i", false, "to the personal inbox")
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
		Use:   "done <id...>",
		Short: "Complete tasks (by number or id prefix)",
		Args:  cobra.MinimumNArgs(1),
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
		Use:   "undo <id...>",
		Short: "Make completed tasks pending again",
		Args:  cobra.MinimumNArgs(1),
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

func newRemoveCmd(a *app) *cobra.Command {
	var f refFlags
	cmd := &cobra.Command{
		Use:     "remove <id...>",
		Aliases: []string{"rm"},
		Short:   "Delete tasks",
		Args:    cobra.MinimumNArgs(1),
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

func newBranchCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "branch",
		Short: "Handle tasks of a branch in the current project",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "share <branch>",
			Short: "Make a branch's tasks shared by every branch",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return runBranch(cmd.Context(), a, args[0], "shared", (*usecase.TaskUsecase).ShareBranch)
			},
		},
		&cobra.Command{
			Use:   "drop <branch>",
			Short: "Delete a branch's tasks",
			Args:  cobra.ExactArgs(1),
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
