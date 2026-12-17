package cmd

import (
	"github.com/spf13/cobra"

	"github.com/byte4cat/ndo/internal/usecase"
)

func newEditCmd(a *app) *cobra.Command {
	var all, done, inbox bool
	cmd := &cobra.Command{
		Use:   "edit",
		Short: "Edit the list as Markdown in $VISUAL or $EDITOR",
		Long: "Opens the list (same tasks as `ndo list`) as Markdown in $VISUAL, $EDITOR or vi.\n" +
			"Check or uncheck boxes, edit text, delete lines, add lines and move lines between\n" +
			"branch sections; only what you changed is written back.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			if inbox {
				scope = usecase.EditScope_Inbox
			}
			result, err := s.Edit.Edit(ctx, usecase.EditInput{
				Dir:         dir,
				Scope:       scope,
				AllBranches: all,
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
	cmd.Flags().BoolVarP(&all, "all", "a", false, "tasks of every branch")
	cmd.Flags().BoolVarP(&done, "done", "d", false, "include completed tasks")
	cmd.Flags().BoolVarP(&inbox, "inbox", "i", false, "the personal inbox")
	return cmd
}
