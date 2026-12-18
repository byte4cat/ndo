package cmd

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/usecase"
)

func newEditCmd(a *app) *cobra.Command {
	var f refFlags
	var done bool
	cmd := &cobra.Command{
		Use:   "edit [id]",
		Short: "Edit the list, or one task, in $VISUAL or $EDITOR",
		Long: "Opens the list (same tasks as `ndo list`) as Markdown in $VISUAL, $EDITOR or vi.\n" +
			"Check or uncheck boxes, edit text, delete lines, add lines and move lines between\n" +
			"branch sections; only what you changed is written back.\n\n" +
			"With a task id, opens only that task: its title on the first line, then a blank\n" +
			"line and its description. Numbers reach the same tasks as for `ndo show`.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: a.completeTasks(&f, usecase.CandidateStatus_Any, taskArgs_One),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if done {
					return errors.New("--done does not apply to a single task: a task id reaches completed tasks too")
				}
				return runEditTask(cmd, a, f, args[0])
			}
			if f.everywhere {
				return errors.New("--everywhere needs a task id: the list editor opens one project or the inbox")
			}
			ctx := cmd.Context()
			s, err := a.open(ctx)
			if err != nil {
				return err
			}
			dir, err := a.getwd()
			if err != nil {
				return err
			}
			scope := usecase.EditScope_Current
			if f.inbox {
				scope = usecase.EditScope_Inbox
			}
			result, err := s.Edit.Edit(ctx, usecase.EditInput{
				Dir:         dir,
				Scope:       scope,
				AllBranches: f.all,
				IncludeDone: done,
				Actor:       s.cfg.Actor,
				Now:         a.deps.Now(),
			})
			if err != nil {
				return err
			}
			for _, t := range result.Skipped {
				a.warnf("skipped %q: someone else deleted it while you were editing", t.Text)
			}
			if a.flags.json {
				return a.printJSON(editView{
					Added:   newTaskViews(result.Added),
					Updated: newTaskViews(result.Updated),
					Removed: newTaskViews(result.Removed),
					Skipped: newTaskViews(result.Skipped),
				})
			}
			if result.IsEmpty() {
				a.printf("no changes\n")
				return nil
			}
			a.printf("added %d, updated %d, removed %d\n", len(result.Added), len(result.Updated), len(result.Removed))
			return nil
		},
	}
	cmd.Flags().BoolVarP(&f.all, "all", "a", false, "tasks of every branch")
	cmd.Flags().BoolVarP(&done, "done", "d", false, "include completed tasks (not with an id)")
	cmd.Flags().BoolVarP(&f.inbox, "inbox", "i", false, "the personal inbox")
	cmd.Flags().BoolVarP(&f.everywhere, "everywhere", "e", false, "with an id: numbers reach every project and the inbox")
	cmd.MarkFlagsMutuallyExclusive("inbox", "everywhere")
	return cmd
}

func runEditTask(cmd *cobra.Command, a *app, f refFlags, ref string) error {
	ctx := cmd.Context()
	s, err := a.open(ctx)
	if err != nil {
		return err
	}
	in, err := a.taskRefs(f, []string{ref})
	if err != nil {
		return err
	}
	result, err := s.Edit.EditTask(ctx, in)
	if err != nil {
		return err
	}
	if a.flags.json {
		return a.printJSON(singleTaskView{Task: newTaskView(result.Task)})
	}
	if !result.Changed {
		a.printf("no changes\n")
		return nil
	}
	return a.printTask(result.Task, "updated")
}
