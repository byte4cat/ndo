package cmd

import (
	"github.com/spf13/cobra"
)

func newBackupCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "backup <file>",
		Short: "Write a consistent copy of the database to a new file",
		Args:  cobra.ExactArgs(1),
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
			path, err := s.Backup.Backup(ctx, dir, args[0])
			if err != nil {
				return err
			}
			if a.flags.json {
				return a.printJSON(backupView{Path: path})
			}
			a.printf("backed up to %s\n", path)
			return nil
		},
	}
}
